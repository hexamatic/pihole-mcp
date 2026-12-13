package pihole_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/hexamatic/pihole-mcp/internal/pihole/piholefake"
)

// newSyncPair returns a source and target fake with clients wired to them.
func newSyncPair(t *testing.T) (srcFake, tgtFake *piholefake.Fake, src, tgt *pihole.Client) {
	t.Helper()
	srcFake = piholefake.New()
	t.Cleanup(srcFake.Close)
	tgtFake = piholefake.New()
	t.Cleanup(tgtFake.Close)
	src = pihole.New(srcFake.URL(), "test", pihole.WithName("primary"), pihole.WithRetry(0, time.Second))
	tgt = pihole.New(tgtFake.URL(), "test", pihole.WithName("secondary"), pihole.WithRetry(0, time.Second))
	return srcFake, tgtFake, src, tgt
}

// seedSource populates the source fake with one entry per category.
func seedSource(f *piholefake.Fake) {
	f.AddGroup("iot", "smart devices", true)
	f.AddList("block", "https://lists.example.com/ads.txt", "ad list", true)
	f.AddDomain("deny", "exact", "ads.example.com", "blocked", true)
	f.AddClient("192.168.1.50", "laptop")
	f.SetHosts("192.168.1.2 pi.hole")
	f.SetCNAMEs("alias.lan,target.lan")
}

func TestComputeDiff_EmptyInstancesInSync(t *testing.T) {
	_, _, src, tgt := newSyncPair(t)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	if len(d.Categories) != len(pihole.DefaultSyncCategories) {
		t.Errorf("categories = %d, want %d", len(d.Categories), len(pihole.DefaultSyncCategories))
	}
	added, changed, removed := d.Totals()
	if added+changed+removed != 0 {
		t.Errorf("Totals() = %d/%d/%d, want all zero", added, changed, removed)
	}
	if !d.InSync(false) || !d.InSync(true) {
		t.Error("empty instances should be in sync with and without prune")
	}
	if d.Source != "primary" || d.Target != "secondary" {
		t.Errorf("Source/Target = %q/%q", d.Source, d.Target)
	}
}

func TestComputeDiff_AddedChangedRemoved(t *testing.T) {
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	seedSource(srcFake)
	// Same domain key on the target with a different comment → changed.
	tgtFake.AddDomain("deny", "exact", "ads.example.com", "different comment", true)
	// Target-only group → removed.
	tgtFake.AddGroup("stale", "no longer on source", true)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	added, changed, removed := d.Totals()
	// Added: group iot, list, client, hosts entry, cname entry = 5.
	// Changed: the domain comment. Removed: the stale group.
	if added != 5 || changed != 1 || removed != 1 {
		t.Errorf("Totals() = %d/%d/%d, want 5/1/1", added, changed, removed)
	}
	if d.InSync(false) || d.InSync(true) {
		t.Error("differing instances must not report in sync")
	}

	byCat := map[string]pihole.CategoryCount{}
	for _, c := range d.Counts() {
		byCat[c.Category] = c
	}
	if c := byCat["groups"]; c.Added != 1 || c.Removed != 1 {
		t.Errorf("groups count = %+v, want 1 added, 1 removed", c)
	}
	if c := byCat["domains"]; c.Changed != 1 {
		t.Errorf("domains count = %+v, want 1 changed", c)
	}
	if c := byCat["local_dns"]; c.Added != 1 {
		t.Errorf("local_dns count = %+v, want 1 added", c)
	}
	if byCat["groups"].Label != "groups" || byCat["cname"].Label != "CNAME records" {
		t.Errorf("labels wrong: %+v", byCat)
	}
}

func TestDiff_PlanOrderingAndPrune(t *testing.T) {
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	seedSource(srcFake)
	tgtFake.AddGroup("stale", "", true)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	plan := d.Plan(false)
	if len(plan) != 6 {
		t.Fatalf("plan steps = %d, want 6 adds", len(plan))
	}
	// Adds run in applyOrder: groups must precede domains.
	if plan[0].Category != "groups" || plan[0].Action != "add" {
		t.Errorf("first step = %+v, want groups add", plan[0])
	}
	for _, s := range plan {
		if s.Action == "delete" {
			t.Errorf("plan without prune contains delete: %+v", s)
		}
	}

	pruned := d.Plan(true)
	if len(pruned) != 7 {
		t.Fatalf("pruned plan steps = %d, want 7", len(pruned))
	}
	last := pruned[len(pruned)-1]
	// Deletes run in reverse category order; the only delete is the stale
	// group, and groups are first in applyOrder, so it must come last.
	if last.Action != "delete" || last.Category != "groups" {
		t.Errorf("last pruned step = %+v, want groups delete", last)
	}
}

func TestDiff_TokenDeterministicAndDriftSensitive(t *testing.T) {
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	seedSource(srcFake)
	tgtFake.AddGroup("stale", "", true)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	first, second := d.Token(false), d.Token(false)
	if first != second {
		t.Errorf("Token is not deterministic: %q vs %q", first, second)
	}
	if d.Token(false) == d.Token(true) {
		t.Error("prune must change the token when removals exist")
	}

	// Drift: an extra source entry changes the plan, so the token changes.
	before := d.Token(false)
	srcFake.AddDomain("allow", "exact", "safe.example.com", "", true)
	d2, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff after drift: %v", err)
	}
	if d2.Token(false) == before {
		t.Error("token unchanged after configuration drift")
	}
}

func TestApplyPlan_ReconcilesTarget(t *testing.T) {
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	seedSource(srcFake)
	tgtFake.AddDomain("deny", "exact", "ads.example.com", "different comment", true)
	tgtFake.AddGroup("stale", "", true)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	res := pihole.ApplyPlan(context.Background(), tgt, d, true)
	if res.Failed != 0 {
		t.Fatalf("ApplyPlan failed ops: %d (%+v)", res.Failed, res.Ops)
	}
	if res.Applied != len(d.Plan(true)) {
		t.Errorf("Applied = %d, want %d", res.Applied, len(d.Plan(true)))
	}

	// The target now matches the source.
	d2, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff after apply: %v", err)
	}
	if !d2.InSync(true) {
		a, c, r := d2.Totals()
		t.Errorf("target not in sync after apply: %d/%d/%d", a, c, r)
	}
	if got := tgtFake.GroupCount(); got != 1 {
		t.Errorf("target groups = %d, want 1 (stale pruned, iot added)", got)
	}
	if got := tgtFake.Hosts(); len(got) != 1 || got[0] != "192.168.1.2 pi.hole" {
		t.Errorf("target hosts = %v", got)
	}
}

func TestApplyPlan_ContinuesPastFailures(t *testing.T) {
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	seedSource(srcFake)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	// Kill the target: every operation should fail, none should abort the run.
	tgtFake.Close()
	res := pihole.ApplyPlan(context.Background(), tgt, d, false)
	if res.Applied != 0 {
		t.Errorf("Applied = %d, want 0 against a dead target", res.Applied)
	}
	if res.Failed != len(res.Ops) || res.Failed == 0 {
		t.Errorf("Failed = %d of %d ops, want all", res.Failed, len(res.Ops))
	}
	for _, op := range res.Ops {
		if op.Err == "" {
			t.Errorf("op %+v missing error", op)
		}
	}
}

func TestApplyPlan_CancelledContext(t *testing.T) {
	srcFake, _, src, tgt := newSyncPair(t)
	seedSource(srcFake)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := pihole.ApplyPlan(ctx, tgt, d, false)
	if res.Applied != 0 {
		t.Errorf("Applied = %d, want 0 with cancelled context", res.Applied)
	}
	if res.Failed != len(res.Ops) {
		t.Errorf("Failed = %d, want %d", res.Failed, len(res.Ops))
	}
	for _, op := range res.Ops {
		if !strings.Contains(op.Err, "context canceled") {
			t.Errorf("op error = %q, want context cancellation", op.Err)
		}
	}
}

// cancelAfterFirstWrite is a transport that cancels the sync's context as soon
// as the first write to the target has completed, and counts every write it
// carries, so a test can see whether any were sent after the cancellation.
type cancelAfterFirstWrite struct {
	base   http.RoundTripper
	cancel context.CancelFunc
	writes int
}

func (c *cancelAfterFirstWrite) RoundTrip(r *http.Request) (*http.Response, error) {
	isWrite := r.Method != http.MethodGet && !strings.HasSuffix(r.URL.Path, "/api/auth")
	resp, err := c.base.RoundTrip(r)
	if isWrite {
		c.writes++
		if c.writes == 1 {
			c.cancel()
		}
	}
	return resp, err
}

// TestApplyPlan_CancelledPartwayStopsWriting covers what mcp-go 1.1 made real:
// a client that cancels, or closes stdin, while a sync is running now cancels
// the request context mid-plan. The sync must stop changing the target at that
// point rather than carry on, and must say which operations it did not run.
// It deliberately does not shield the writes with context.WithoutCancel: a user
// who cancels a destructive sync means stop, and the snapshot taken before the
// plan runs is the way back.
func TestApplyPlan_CancelledPartwayStopsWriting(t *testing.T) {
	srcFake, tgtFake, src, _ := newSyncPair(t)
	seedSource(srcFake)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := &cancelAfterFirstWrite{base: http.DefaultTransport, cancel: cancel}
	tgt := pihole.New(tgtFake.URL(), "test", pihole.WithName("secondary"), pihole.WithRetry(0, time.Second),
		pihole.WithHTTPClient(&http.Client{Transport: rt}))

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, pihole.DefaultSyncCategories)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	planned := len(d.Plan(false))
	if planned < 3 {
		t.Fatalf("the plan has %d operations; this test needs several to cancel between", planned)
	}

	res := pihole.ApplyPlan(ctx, tgt, d, false)

	// Counted against the plan, not against res.Ops: a sync that returned as
	// soon as it saw the cancellation would leave the skipped operations out of
	// Ops altogether, and every check below would then pass on an empty loop.
	if len(res.Ops) != planned {
		t.Fatalf("the result reports %d of the %d planned operations; skipped ones must be reported, not dropped", len(res.Ops), planned)
	}
	if rt.writes != 1 {
		t.Errorf("%d writes reached the target, want exactly 1: the sync kept writing after it was cancelled", rt.writes)
	}
	if res.Applied != 1 {
		t.Errorf("Applied = %d, want 1 (the write that finished before the cancellation)", res.Applied)
	}
	if res.Failed != len(res.Ops)-1 {
		t.Errorf("Failed = %d of %d ops, want every operation after the first", res.Failed, len(res.Ops))
	}
	for _, op := range res.Ops[1:] {
		if !strings.Contains(op.Err, "context canceled") {
			t.Errorf("op %s %s (%s) error = %q, want it reported as cancelled", op.Action, op.Category, op.Item, op.Err)
		}
	}
}

func TestDiff_TokenKeepsSourceAndTargetApart(t *testing.T) {
	// The token hashed the two names joined by "->", which an instance name
	// may contain, so a token for one pair confirmed a sync between another.
	a := &pihole.Diff{Source: "east", Target: "lab->west"}
	b := &pihole.Diff{Source: "east->lab", Target: "west"}
	if a.Token(true) == b.Token(true) {
		t.Errorf("a token for east → lab->west also confirms east->lab → west (%s)", a.Token(true))
	}
}

// targetWithGroupInUse gives the source and target FTL's Default group and
// the target a group of its own, kids, that the client 192.168.1.50 on both
// instances belongs to on the target.
func targetWithGroupInUse(srcFake, tgtFake *piholefake.Fake) {
	srcFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("kids", "child devices", true)
	srcFake.AddClient("192.168.1.50", "laptop")
	tgtFake.AddClient("192.168.1.50", "laptop")
	tgtFake.SetClientGroups("192.168.1.50", "Default", "kids")
}

func TestApplyPlan_KeepsAGroupThatSurvivingEntriesStillUse(t *testing.T) {
	// FTL deletes a group's memberships with the group, so pruning kids took
	// the client out of it: a change the plan, which showed only the group,
	// never mentioned. The client is outside the synced categories, so the
	// plan could not have shown it either.
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	targetWithGroupInUse(srcFake, tgtFake)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, []pihole.SyncCategory{pihole.CategoryGroups})
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	if steps := d.Plan(true); len(steps) != 1 || steps[0].Action != "delete" || steps[0].Item != "kids" {
		t.Fatalf("setup: plan = %+v, want only the deletion of kids", steps)
	}

	res := pihole.ApplyPlan(context.Background(), tgt, d, true)

	if got := tgtFake.ClientGroups("192.168.1.50"); !slices.Equal(got, []string{"Default", "kids"}) {
		t.Errorf("client 192.168.1.50 is in %v after the sync, want [Default kids]: it left a group the plan only showed being deleted", got)
	}
	if tgtFake.GroupCount() != 2 {
		t.Errorf("target groups = %d, want 2 (Default and kids): kids is still in use and must not be deleted", tgtFake.GroupCount())
	}
	if res.Applied != 0 || res.Failed != 1 || len(res.Ops) != 1 || !strings.Contains(res.Ops[0].Err, "client 192.168.1.50") {
		t.Errorf("the refused step should fail and name the client that still uses kids, got %+v", res)
	}
}

func TestApplyPlan_DeletesAGroupUsedOnlyByEntriesItAlsoDeletes(t *testing.T) {
	// An entry the same plan deletes does not keep its group alive, unless
	// its own delete fails: then it survives, and so must the group.
	for _, tc := range []struct {
		name       string
		failDelete bool
	}{
		{"the entry is deleted first", false},
		{"the entry's delete fails", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srcFake, tgtFake, src, _ := newSyncPair(t)
			srcFake.AddGroup("Default", "", true)
			tgtFake.AddGroup("Default", "", true)
			tgtFake.AddGroup("stale", "", true)
			srcFake.AddDomain("deny", "exact", "keep.example.com", "", true)
			tgtFake.AddDomain("deny", "exact", "keep.example.com", "", true)
			tgtFake.AddDomain("deny", "exact", "old.example.com", "", true)
			tgtFake.SetDomainGroups("deny", "exact", "old.example.com", "stale")

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.failDelete && r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/domains/") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"key":"bad_request","message":"refused"}}`))
					return
				}
				tgtFake.Handler().ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			tgt := pihole.New(srv.URL, "test", pihole.WithName("secondary"), pihole.WithRetry(0, time.Second))

			d, err := pihole.ComputeDiff(context.Background(), src, tgt,
				[]pihole.SyncCategory{pihole.CategoryGroups, pihole.CategoryDomains})
			if err != nil {
				t.Fatalf("ComputeDiff: %v", err)
			}
			res := pihole.ApplyPlan(context.Background(), tgt, d, true)

			wantGroups := 1 // Default
			if tc.failDelete {
				wantGroups = 2 // Default and stale
			}
			if got := tgtFake.GroupCount(); got != wantGroups {
				t.Errorf("target groups = %d, want %d (ops: %+v)", got, wantGroups, res.Ops)
			}
			if tc.failDelete && (res.Failed != 2 || !strings.Contains(res.Ops[len(res.Ops)-1].Err, "old.example.com")) {
				t.Errorf("the group delete should be refused, naming the rule that survived: %+v", res.Ops)
			}
			if !tc.failDelete && res.Failed != 0 {
				t.Errorf("the rule went first, so nothing uses stale: %+v", res.Ops)
			}
		})
	}
}

func TestParseSyncCategory(t *testing.T) {
	for _, c := range pihole.DefaultSyncCategories {
		got, err := pihole.ParseSyncCategory(string(c))
		if err != nil || got != c {
			t.Errorf("pihole.ParseSyncCategory(%q) = %q, %v", c, got, err)
		}
	}
	if _, err := pihole.ParseSyncCategory(" groups "); err != nil {
		t.Errorf("whitespace should be trimmed: %v", err)
	}
	_, err := pihole.ParseSyncCategory("bogus")
	if err == nil {
		t.Fatal("expected error for unknown category")
	}
	if !strings.Contains(err.Error(), "bogus") || !strings.Contains(err.Error(), "valid categories") {
		t.Errorf("error %q should name the input and list valid categories", err)
	}
}

func TestApplyPlan_ReadsTheGroupsMembersWhenItDeletesIt(t *testing.T) {
	// The membership check used what the plan read, so a client that joined
	// the group between the plan and the apply was taken out of it with the
	// group.
	srcFake, tgtFake, src, tgt := newSyncPair(t)
	srcFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("kids", "child devices", true)

	d, err := pihole.ComputeDiff(context.Background(), src, tgt, []pihole.SyncCategory{pihole.CategoryGroups})
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	if inUse, err := d.GroupsInUse(context.Background(), tgt); err != nil || len(inUse) != 0 {
		t.Fatalf("setup: kids should be unused at plan time, got %+v, %v", inUse, err)
	}

	tgtFake.AddClient("192.168.1.60", "joined after the plan")
	tgtFake.SetClientGroups("192.168.1.60", "kids")
	res := pihole.ApplyPlan(context.Background(), tgt, d, true)

	if got := tgtFake.ClientGroups("192.168.1.60"); !slices.Equal(got, []string{"kids"}) {
		t.Errorf("client 192.168.1.60 is in %v, want [kids]", got)
	}
	if res.Failed != 1 || len(res.Ops) != 1 || !strings.Contains(res.Ops[0].Err, "client 192.168.1.60") {
		t.Errorf("the group delete should fail and name the client that joined, got %+v", res)
	}
}

func TestApplyPlan_KeepsAGroupWhenADeletedMemberIsBack(t *testing.T) {
	// The check at delete time skipped any entry this sync had deleted, so
	// one that someone put back in the group meanwhile lost its membership.
	srcFake, tgtFake, src, _ := newSyncPair(t)
	srcFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("Default", "", true)
	tgtFake.AddGroup("kids", "", true)
	tgtFake.AddClient("192.168.1.70", "only on the target")
	tgtFake.SetClientGroups("192.168.1.70", "kids")

	// Another administrator puts the client back, in kids, as soon as the
	// sync deletes it.
	inner := tgtFake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r)
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/clients/") {
			tgtFake.AddClient("192.168.1.70", "put back")
			tgtFake.SetClientGroups("192.168.1.70", "kids")
		}
	}))
	t.Cleanup(srv.Close)
	tgt := pihole.New(srv.URL, "test", pihole.WithName("secondary"), pihole.WithRetry(0, time.Second))

	cats := []pihole.SyncCategory{pihole.CategoryGroups, pihole.CategoryClients}
	d, err := pihole.ComputeDiff(context.Background(), src, tgt, cats)
	if err != nil {
		t.Fatalf("ComputeDiff: %v", err)
	}
	res := pihole.ApplyPlan(context.Background(), tgt, d, true)

	if tgtFake.GroupCount() != 2 {
		t.Errorf("kids was deleted while a client was back in it: %+v", res)
	}
	if got := tgtFake.ClientGroups("192.168.1.70"); !slices.Equal(got, []string{"kids"}) {
		t.Errorf("client 192.168.1.70 is in %v, want [kids]", got)
	}
}
