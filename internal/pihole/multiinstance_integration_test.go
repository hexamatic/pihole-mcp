//go:build integration

package pihole

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// multiRegistry builds a two-instance registry from PIHOLE_1_*/PIHOLE_2_*,
// falling back to the CI compose defaults (8081 + 8082). Tests that need a
// second instance skip when only one is configured.
func multiRegistry(t *testing.T) *Registry {
	t.Helper()
	url1 := envOr("PIHOLE_1_URL", "http://localhost:8081")
	url2 := envOr("PIHOLE_2_URL", "")
	if url2 == "" {
		t.Skip("PIHOLE_2_URL not set; skipping multi-instance integration test")
	}
	return NewRegistry([]InstanceConfig{
		{Name: "primary", URL: url1, Password: envOr("PIHOLE_1_PASSWORD", "test")},
		{Name: "secondary", URL: url2, Password: envOr("PIHOLE_2_PASSWORD", "test")},
	}, WithTimeout(15*time.Second))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func TestIntegrationMulti_Routing(t *testing.T) {
	reg := multiRegistry(t)
	defer reg.Close()

	if got := reg.Names(); len(got) != 2 || got[0] != "primary" {
		t.Fatalf("unexpected instance names: %v", got)
	}
	if reg.Default().Name() != "primary" {
		t.Errorf("default should be primary, got %s", reg.Default().Name())
	}
	for _, name := range reg.Names() {
		c, err := reg.Get(name)
		if err != nil {
			t.Fatalf("Get(%s): %v", name, err)
		}
		var s StatsSummary
		if err := c.Get(context.Background(), "/stats/summary", &s); err != nil {
			t.Errorf("instance %s unreachable: %v", name, err)
		}
	}
}

// TestIntegrationMulti_DiffSyncRoundTrip adds a unique allow rule on the
// primary, syncs the domains category to the secondary, and verifies the two
// converge. It cleans up the rule on both instances afterwards.
func TestIntegrationMulti_DiffSyncRoundTrip(t *testing.T) {
	reg := multiRegistry(t)
	defer reg.Close()
	ctx := context.Background()

	source := reg.Default()
	target, err := reg.Get("secondary")
	if err != nil {
		t.Fatal(err)
	}

	const marker = "sync-roundtrip-test.example.com"
	addPath := "/domains/allow/exact"
	singlePath := addPath + "/" + marker
	defer func() {
		_ = source.Delete(ctx, singlePath)
		_ = target.Delete(ctx, singlePath)
	}()

	if err := source.Post(ctx, addPath, map[string]any{"domain": marker, "comment": "roundtrip", "enabled": true}, nil); err != nil {
		t.Fatalf("seed source: %v", err)
	}

	diff, err := ComputeDiff(ctx, source, target, []SyncCategory{CategoryDomains})
	if err != nil {
		t.Fatalf("compute diff: %v", err)
	}
	if !containsMarker(diff.Plan(false), marker) {
		t.Fatalf("expected the seeded domain in the plan, got %+v", diff.Plan(false))
	}

	res := ApplyPlan(ctx, target, diff, false)
	if res.Failed != 0 {
		t.Fatalf("apply had failures: %+v", res.Ops)
	}

	after, err := ComputeDiff(ctx, source, target, []SyncCategory{CategoryDomains})
	if err != nil {
		t.Fatalf("re-diff: %v", err)
	}
	if !after.InSync(false) {
		t.Errorf("expected domains in sync after apply; plan still: %+v", after.Plan(false))
	}
}

func containsMarker(steps []PlanStep, marker string) bool {
	for _, s := range steps {
		if strings.Contains(s.Item, marker) {
			return true
		}
	}
	return false
}

// TestIntegrationMulti_PruneKeepsAGroupStillInUse puts a client on the
// secondary in a group only the secondary has, and checks that a pruning
// sync of groups names the client and leaves the group and the membership in
// place. FTL removes a deleted group's memberships with it, which is what
// the refusal guards against. It removes the client and group afterwards.
func TestIntegrationMulti_PruneKeepsAGroupStillInUse(t *testing.T) {
	reg := multiRegistry(t)
	defer reg.Close()
	ctx := context.Background()

	source := reg.Default()
	target, err := reg.Get("secondary")
	if err != nil {
		t.Fatal(err)
	}

	const group, client = "sync-it-in-use", "10.99.99.98"
	defer func() {
		_ = target.Delete(ctx, "/clients/"+client)
		_ = target.Delete(ctx, "/groups/"+group)
	}()
	var created GroupsResponse
	if err := target.Post(ctx, "/groups", map[string]any{"name": group, "enabled": true}, &created); err != nil || len(created.Groups) != 1 {
		t.Fatalf("seed group: %v (%+v)", err, created)
	}
	id := created.Groups[0].ID
	if err := target.Post(ctx, "/clients", map[string]any{"client": client, "groups": []int{0, id}}, nil); err != nil {
		t.Fatalf("seed client: %v", err)
	}

	diff, err := ComputeDiff(ctx, source, target, []SyncCategory{CategoryGroups})
	if err != nil {
		t.Fatalf("compute diff: %v", err)
	}
	inUse, err := diff.GroupsInUse(ctx, target)
	if err != nil {
		t.Fatalf("groups in use: %v", err)
	}
	var named bool
	for _, g := range inUse {
		named = named || (g.Group == group && slices.Contains(g.Users, "client "+client))
	}
	if !named {
		t.Fatalf("a prune should report %s as still used by client %s, got %+v", group, client, inUse)
	}

	// Apply only when deleting the seeded group is the whole plan, so the
	// test changes nothing else on the secondary.
	if steps := diff.Plan(true); len(steps) != 1 || steps[0].Item != group {
		t.Skipf("the secondary has other groups the primary lacks, so a pruning apply would change them: %+v", steps)
	}
	res := ApplyPlan(ctx, target, diff, true)
	if res.Failed != 1 || res.Applied != 0 {
		t.Errorf("the group delete should be refused, got %+v", res)
	}
	var clients ClientsResponse
	if err := target.Get(ctx, "/clients/"+client, &clients); err != nil || len(clients.Clients) != 1 {
		t.Fatalf("read the client back: %v (%+v)", err, clients)
	}
	if !slices.Contains(clients.Clients[0].Groups, id) {
		t.Errorf("client %s left %s: groups %v", client, group, clients.Clients[0].Groups)
	}
}

// TestIntegrationMulti_FileListsAllowedOnAFixedRelease checks the file://
// list guard reads the real version reply: both dev Pi-holes run a release
// that restricts file:// lists.
func TestIntegrationMulti_FileListsAllowedOnAFixedRelease(t *testing.T) {
	reg := multiRegistry(t)
	defer reg.Close()
	for _, name := range reg.Names() {
		c, err := reg.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckFileLists(context.Background(), c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
