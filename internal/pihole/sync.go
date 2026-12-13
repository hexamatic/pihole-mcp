package pihole

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// SyncCategory identifies a class of configuration that can be compared and
// synchronised between two Pi-hole instances.
type SyncCategory string

const (
	// CategoryGroups covers Pi-hole groups (compared by name).
	CategoryGroups SyncCategory = "groups"
	// CategoryLists covers adlist/allowlist subscriptions (by address+type).
	CategoryLists SyncCategory = "lists"
	// CategoryDomains covers allow/deny exact and regex rules.
	CategoryDomains SyncCategory = "domains"
	// CategoryClients covers configured clients (by identifier).
	CategoryClients SyncCategory = "clients"
	// CategoryLocalDNS covers local DNS A/AAAA host records (dns.hosts).
	CategoryLocalDNS SyncCategory = "local_dns"
	// CategoryCNAME covers local CNAME records (dns.cnameRecords).
	CategoryCNAME SyncCategory = "cname"
)

// DefaultSyncCategories is the safe, network-wide-policy set synced by default.
// Host-specific and identity/secret configuration (DHCP, interface bindings,
// passwords, TLS, sessions) is deliberately excluded and never synced.
//
// Group *membership* associations are not synced: Pi-hole group IDs are
// instance-local and not portable, so only entity existence, comment, and
// enabled state are reconciled. Groups themselves are synced by name.
var DefaultSyncCategories = []SyncCategory{
	CategoryGroups,
	CategoryLists,
	CategoryDomains,
	CategoryClients,
	CategoryLocalDNS,
	CategoryCNAME,
}

// applyOrder is the order categories are created/updated in, so that
// referenced entities (groups) exist before entities that may reference them.
// Deletes run in reverse.
var applyOrder = []SyncCategory{
	CategoryGroups,
	CategoryLists,
	CategoryDomains,
	CategoryClients,
	CategoryLocalDNS,
	CategoryCNAME,
}

// categoryLabels gives each category a short human-readable name.
var categoryLabels = map[SyncCategory]string{
	CategoryGroups:   "groups",
	CategoryLists:    "lists",
	CategoryDomains:  "domains",
	CategoryClients:  "clients",
	CategoryLocalDNS: "local DNS records",
	CategoryCNAME:    "CNAME records",
}

// ParseSyncCategory validates a category name supplied by a caller.
func ParseSyncCategory(name string) (SyncCategory, error) {
	c := SyncCategory(strings.TrimSpace(name))
	if _, ok := categoryReaders[c]; ok {
		return c, nil
	}
	valid := make([]string, 0, len(categoryReaders))
	for k := range categoryReaders {
		valid = append(valid, string(k))
	}
	sort.Strings(valid)
	return "", fmt.Errorf("unknown sync category %q; valid categories: %s", name, strings.Join(valid, ", "))
}

// item is one comparable configuration entry within a category. The add,
// update, and delete closures capture the data needed to reconcile this entry;
// they run against the client passed in at apply time (the target).
type item struct {
	key     string // stable cross-instance identity
	label   string // human-readable description for plan output
	compare string // canonical value for change detection ("" disables updates)
	// before is the target's compare value, set on an entry the plan updates
	// so the plan can show what it replaces.
	before string
	// entry is the API path of a list entry (a rule, list, group or
	// client), which the sync locks as the update tools do. Empty for the
	// DNS arrays, which lock their whole setting instead.
	entry string
	// groupID is a group's id on the instance it was read from, which is
	// how FTL records the rules, lists and clients that belong to it.
	groupID int
	// fileList marks a list that reads a local file.
	fileList bool
	add      writeFunc
	update   writeFunc
	delete   writeFunc
}

// writeFunc makes one change on the target. restart is meaningful only for a
// category whose writes restart FTL (dns.cnameRecords); the rest
// ignore it.
type writeFunc func(ctx context.Context, c *Client, restart bool) error

// reader reads a category's entries from one instance, keyed by identity.
type reader func(ctx context.Context, c *Client) (map[string]item, error)

var categoryReaders = map[SyncCategory]reader{
	CategoryGroups:   readGroups,
	CategoryLists:    readLists,
	CategoryDomains:  readDomains,
	CategoryClients:  readClients,
	CategoryLocalDNS: readLocalDNS,
	CategoryCNAME:    readCNAMEs,
}

func readDomains(ctx context.Context, c *Client) (map[string]item, error) {
	domains, err := readListField[Domain](ctx, c, "/domains", "domains")
	if err != nil {
		return nil, err
	}
	m := make(map[string]item, len(domains))
	for _, d := range domains {
		d := d
		key, label := domainIdentity(d)
		base := fmt.Sprintf("/domains/%s/%s", d.Type, d.Kind)
		single := base + "/" + EscapePathSegment(d.Domain)
		m[key] = item{
			key:     key,
			entry:   single,
			label:   label,
			compare: fmt.Sprintf("enabled=%v;comment=%s", d.Enabled, d.Comment),
			add: func(ctx context.Context, c *Client, _ bool) error {
				return c.Post(ctx, base, map[string]any{"domain": d.Domain, "comment": d.Comment, "enabled": d.Enabled}, nil)
			},
			update: func(ctx context.Context, c *Client, _ bool) error {
				return c.Put(ctx, single, map[string]any{"comment": d.Comment, "enabled": d.Enabled}, nil)
			},
			delete: func(ctx context.Context, c *Client, _ bool) error {
				return c.Delete(ctx, single)
			},
		}
	}
	return m, nil
}

// domainIdentity, listIdentity and clientIdentity give an entry's
// cross-instance key and its label in a plan.
func domainIdentity(d Domain) (key, label string) {
	return strings.Join([]string{"domain", d.Type, d.Kind, d.Domain}, "|"), fmt.Sprintf("%s (%s/%s)", d.Domain, d.Type, d.Kind)
}

func listIdentity(l List) (key, label string) {
	return strings.Join([]string{"list", l.Type, l.Address}, "|"), fmt.Sprintf("%s (%s)", l.Address, l.Type)
}

func clientIdentity(cl ClientEntry) (key, label string) {
	return "client|" + cl.Client, cl.Client
}

func readLists(ctx context.Context, c *Client) (map[string]item, error) {
	lists, err := readListField[List](ctx, c, "/lists", "lists")
	if err != nil {
		return nil, err
	}
	m := make(map[string]item, len(lists))
	for _, l := range lists {
		l := l
		key, label := listIdentity(l)
		single := "/lists/" + EscapePathSegment(l.Address) + "?type=" + url.QueryEscape(l.Type)
		m[key] = item{
			key:      key,
			entry:    single,
			label:    label,
			fileList: IsFileList(l.Address),
			compare:  fmt.Sprintf("enabled=%v;comment=%s", l.Enabled, l.Comment),
			add: func(ctx context.Context, c *Client, _ bool) error {
				// pihole_lists_add refuses a file:// list on an FTL release
				// that lets one read any file; a sync copied one straight in.
				if err := checkFileListWrite(ctx, c, l.Address); err != nil {
					return err
				}
				return c.Post(ctx, "/lists?type="+url.QueryEscape(l.Type), map[string]any{"address": l.Address, "comment": l.Comment, "enabled": l.Enabled}, nil)
			},
			update: func(ctx context.Context, c *Client, _ bool) error {
				// An update can enable a file:// list, and FTL creates the
				// list if it has gone since the diff, so it is held to the
				// same check as an add.
				if err := checkFileListWrite(ctx, c, l.Address); err != nil {
					return err
				}
				return c.Put(ctx, single, map[string]any{"comment": l.Comment, "enabled": l.Enabled, "type": l.Type}, nil)
			},
			delete: func(ctx context.Context, c *Client, _ bool) error {
				return c.Delete(ctx, single)
			},
		}
	}
	return m, nil
}

// checkFileListWrite refuses to add or update a file:// list on a target
// whose FTL release lets one read any file Pi-hole can read, or whose release
// cannot be read.
func checkFileListWrite(ctx context.Context, c *Client, address string) error {
	if !IsFileList(address) {
		return nil
	}
	if err := CheckFileLists(ctx, c); err != nil {
		var unsafe *UnsafeFileListError
		if errors.As(err, &unsafe) {
			return fmt.Errorf("refused a file:// list: %w", err)
		}
		return fmt.Errorf("refused a file:// list, since the target's FTL release could not be read: %w", err)
	}
	return nil
}

func readGroups(ctx context.Context, c *Client) (map[string]item, error) {
	groups, err := readListField[Group](ctx, c, "/groups", "groups")
	if err != nil {
		return nil, err
	}
	m := make(map[string]item, len(groups))
	for _, g := range groups {
		g := g
		key := "group|" + g.Name
		single := "/groups/" + EscapePathSegment(g.Name)
		m[key] = item{
			key:     key,
			entry:   single,
			label:   g.Name,
			groupID: g.ID,
			compare: fmt.Sprintf("enabled=%v;comment=%s", g.Enabled, g.Comment),
			add: func(ctx context.Context, c *Client, _ bool) error {
				return c.Post(ctx, "/groups", map[string]any{"name": g.Name, "comment": g.Comment, "enabled": g.Enabled}, nil)
			},
			update: func(ctx context.Context, c *Client, _ bool) error {
				return c.Put(ctx, single, map[string]any{"comment": g.Comment, "enabled": g.Enabled}, nil)
			},
			delete: func(ctx context.Context, c *Client, _ bool) error {
				return c.Delete(ctx, single)
			},
		}
	}
	return m, nil
}

func readClients(ctx context.Context, c *Client) (map[string]item, error) {
	clients, err := readListField[ClientEntry](ctx, c, "/clients", "clients")
	if err != nil {
		return nil, err
	}
	m := make(map[string]item, len(clients))
	for _, cl := range clients {
		cl := cl
		key, label := clientIdentity(cl)
		single := "/clients/" + EscapePathSegment(cl.Client)
		m[key] = item{
			key:     key,
			entry:   single,
			label:   label,
			compare: "comment=" + cl.Comment,
			add: func(ctx context.Context, c *Client, _ bool) error {
				return c.Post(ctx, "/clients", map[string]any{"client": cl.Client, "comment": cl.Comment}, nil)
			},
			update: func(ctx context.Context, c *Client, _ bool) error {
				return c.Put(ctx, single, map[string]any{"comment": cl.Comment}, nil)
			},
			delete: func(ctx context.Context, c *Client, _ bool) error {
				return c.Delete(ctx, single)
			},
		}
	}
	return m, nil
}

// readListField reads the list called field from the reply to path. A
// reply without the list is an error rather than an empty list. Decoded as
// empty, a reply that lacked it, such as an empty object from a proxy, made
// a pruning sync delete every entry on the target.
func readListField[T any](ctx context.Context, c *Client, path, field string) ([]T, error) {
	var raw map[string]json.RawMessage
	if err := c.Get(ctx, path, &raw); err != nil {
		return nil, err
	}
	data, ok := raw[field]
	if !ok || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, fmt.Errorf("pi-hole's reply to %s has no %q list, so it cannot be compared", path, field)
	}
	var out []T
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode the %q list from %s: %w", field, path, err)
	}
	return out, nil
}

func readLocalDNS(ctx context.Context, c *Client) (map[string]item, error) {
	return readDNSArray(ctx, c, "hosts", "host", false)
}

func readCNAMEs(ctx context.Context, c *Client) (map[string]item, error) {
	return readDNSArray(ctx, c, "cnameRecords", "cname", true)
}

// categorySettings are the config settings a category's writes change, which
// a write locks so it cannot land between another writer's read of the
// setting and its write of the whole setting back (Client.LockSettings).
var categorySettings = map[SyncCategory]string{
	CategoryLocalDNS: "dns.hosts",
	CategoryCNAME:    "dns.cnameRecords",
}

// readDNSArray reads a string-array config value under the dns section
// (e.g. hosts, cnameRecords). Each entry is an opaque string: there is no
// change detection (compare is empty), only add and remove.
//
// For a field whose writes restart FTL (restarts), each write says whether
// it should: ApplyPlan lets only the last one restart.
func readDNSArray(ctx context.Context, c *Client, field, kind string, restarts bool) (map[string]item, error) {
	var resp ConfigResponse
	if err := c.Get(ctx, "/config/dns", &resp); err != nil {
		return nil, err
	}
	// FTL nests a config item under its full path from the root: a request for
	// dns.hosts comes back as {"config":{"dns":{"hosts":[...]}}}. Reading
	// resp.Config[field] read the wrapper, found nothing, and discarded the
	// error, so a sync against a real Pi-hole saw zero local DNS and CNAME
	// records and reported them as in sync.
	//
	// A reply without the array is an error rather than an empty list: read
	// as empty, it made a pruning sync delete every record on the target.
	dns, _ := resp.Config["dns"].(map[string]any)
	raw, ok := dns[field].([]any)
	if !ok {
		return nil, fmt.Errorf("pi-hole's reply to /config/dns has no dns.%s list, so it cannot be compared", field)
	}
	m := make(map[string]item, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		key := kind + "|" + s
		path := "/config/dns/" + field + "/" + EscapePathSegment(s)
		pathFor := func(restart bool) string {
			if restarts && !restart {
				return path + "?restart=false"
			}
			return path
		}
		m[key] = item{
			key:   key,
			label: s,
			add: func(ctx context.Context, c *Client, restart bool) error {
				return c.Put(ctx, pathFor(restart), nil, nil)
			},
			delete: func(ctx context.Context, c *Client, restart bool) error {
				return c.Delete(ctx, pathFor(restart))
			},
		}
	}
	return m, nil
}

// CategoryDiff holds the per-category differences between source and target.
type CategoryDiff struct {
	Category SyncCategory
	// sourceCount is how many entries the source has in this category.
	sourceCount int
	added       []item
	changed     []item
	removed     []item
}

// Diff is the full set of differences between a source and a target instance.
type Diff struct {
	Source     string
	Target     string
	Categories []CategoryDiff
}

// groupUser is a rule, list or client that belongs to a group.
type groupUser struct {
	key   string // the entry's item key, to match it against a plan's deletes
	label string // "client 192.168.1.50", "rule ads.example.com (deny/exact)"
}

// ComputeDiff reads every requested category from both instances and computes
// what would need to change on the target to match the source. It performs no
// writes.
func ComputeDiff(ctx context.Context, source, target *Client, cats []SyncCategory) (*Diff, error) {
	d := &Diff{Source: source.Name(), Target: target.Name()}
	for _, cat := range cats {
		rd, ok := categoryReaders[cat]
		if !ok {
			return nil, fmt.Errorf("unknown sync category %q", cat)
		}
		src, err := rd(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("read %s from %s: %w", cat, source.Name(), err)
		}
		tgt, err := rd(ctx, target)
		if err != nil {
			return nil, fmt.Errorf("read %s from %s: %w", cat, target.Name(), err)
		}

		cd := CategoryDiff{Category: cat, sourceCount: len(src)}
		for _, k := range sortedKeys(src) {
			s := src[k]
			t, ok := tgt[k]
			switch {
			case !ok:
				cd.added = append(cd.added, s)
			case s.compare != "" && s.compare != t.compare:
				s.before = t.compare
				cd.changed = append(cd.changed, s)
			}
		}
		for _, k := range sortedKeys(tgt) {
			if _, ok := src[k]; !ok {
				cd.removed = append(cd.removed, tgt[k])
			}
		}
		d.Categories = append(d.Categories, cd)
	}
	return d, nil
}

// readGroupUsers reads the target's rules, lists and clients, whether or not
// the sync compares their categories, and returns those that belong to each
// of groups. FTL takes a deleted group's members out of it with it (verified
// against FTL v6.9: a client in groups [0,1] read back as [0] after group 1
// was deleted), so a pruning sync must know who still uses a group it
// deletes.
func readGroupUsers(ctx context.Context, c *Client, groups []item) (map[string][]groupUser, error) {
	byID := make(map[int]string, len(groups))
	for _, g := range groups {
		byID[g.groupID] = g.key
	}
	out := map[string][]groupUser{}
	note := func(ids []int, key, label string) {
		for _, id := range ids {
			if g, ok := byID[id]; ok {
				out[g] = append(out[g], groupUser{key: key, label: label})
			}
		}
	}

	domains, err := readListField[Domain](ctx, c, "/domains", "domains")
	if err != nil {
		return nil, err
	}
	for _, d := range domains {
		key, label := domainIdentity(d)
		note(d.Groups, key, "rule "+label)
	}
	lists, err := readListField[List](ctx, c, "/lists", "lists")
	if err != nil {
		return nil, err
	}
	for _, l := range lists {
		key, label := listIdentity(l)
		note(l.Groups, key, "list "+label)
	}
	clients, err := readListField[ClientEntry](ctx, c, "/clients", "clients")
	if err != nil {
		return nil, err
	}
	for _, cl := range clients {
		key, label := clientIdentity(cl)
		note(cl.Groups, key, "client "+label)
	}
	return out, nil
}

func sortedKeys(m map[string]item) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// CategoryCount summarises the diff for one category.
type CategoryCount struct {
	Category string
	Label    string
	Added    int
	Changed  int
	Removed  int
}

// Counts returns per-category summary counts in category order.
func (d *Diff) Counts() []CategoryCount {
	out := make([]CategoryCount, 0, len(d.Categories))
	for _, cd := range d.Categories {
		out = append(out, CategoryCount{
			Category: string(cd.Category),
			Label:    categoryLabels[cd.Category],
			Added:    len(cd.added),
			Changed:  len(cd.changed),
			Removed:  len(cd.removed),
		})
	}
	return out
}

// Totals returns the aggregate add/change/remove counts across all categories.
func (d *Diff) Totals() (added, changed, removed int) {
	for _, cd := range d.Categories {
		added += len(cd.added)
		changed += len(cd.changed)
		removed += len(cd.removed)
	}
	return added, changed, removed
}

// PruneWipes returns the categories in which a pruning sync would delete
// every entry on the target because the source has none. That is far more
// often a source that is new, misconfigured or answering oddly than an intent
// to empty the target, so the sync tool refuses it.
func (d *Diff) PruneWipes() []CategoryCount {
	var out []CategoryCount
	for _, c := range d.Categories {
		if c.sourceCount == 0 && len(c.removed) > 0 {
			out = append(out, CategoryCount{Category: string(c.Category), Label: categoryLabels[c.Category], Removed: len(c.removed)})
		}
	}
	return out
}

// GroupInUse is a group a pruning sync would delete from the target while
// entries the sync keeps there still belong to it.
type GroupInUse struct {
	Group string
	// Users names those entries ("client 192.168.1.50"), sorted. The names
	// come from the network.
	Users []string
}

// GroupsInUse returns the groups a pruning sync would delete that rules,
// lists or clients staying on the target still belong to, including entries
// in categories the sync does not compare. Deleting one would take them out
// of it too, a change the plan cannot show, so the sync tool refuses it. An
// entry the same plan deletes does not count. It reads the target's rules,
// lists and clients only when the plan deletes a group, so a sync that
// deletes none needs nothing beyond its own categories.
func (d *Diff) GroupsInUse(ctx context.Context, target *Client) ([]GroupInUse, error) {
	groups := d.removedGroups()
	if len(groups) == 0 {
		return nil, nil
	}
	users, err := readGroupUsers(ctx, target, groups)
	if err != nil {
		return nil, fmt.Errorf("read which entries on %s belong to the groups only it has: %w", target.Name(), err)
	}
	deleted := map[string]bool{}
	for _, cd := range d.Categories {
		for _, it := range cd.removed {
			deleted[it.key] = true
		}
	}
	var out []GroupInUse
	for _, g := range groups {
		if names := survivors(users[g.key], deleted); len(names) > 0 {
			out = append(out, GroupInUse{Group: g.label, Users: names})
		}
	}
	return out, nil
}

// removedGroups returns the groups only the target has.
func (d *Diff) removedGroups() []item {
	for _, cd := range d.Categories {
		if cd.Category == CategoryGroups {
			return cd.removed
		}
	}
	return nil
}

// survivors returns the labels of the members that are not in deleted,
// sorted.
func survivors(members []groupUser, deleted map[string]bool) []string {
	var out []string
	for _, u := range members {
		if !deleted[u.key] {
			out = append(out, u.label)
		}
	}
	sort.Strings(out)
	return out
}

// FileListsWritten returns the file:// lists the plan adds to the target or
// updates there, which it may do only on an FTL release that restricts what
// they can read (CheckFileLists). An update counts: it can enable one.
func (d *Diff) FileListsWritten() []string {
	var out []string
	for _, cd := range d.Categories {
		if cd.Category != CategoryLists {
			continue
		}
		for _, it := range append(append([]item(nil), cd.added...), cd.changed...) {
			if it.fileList {
				out = append(out, it.label)
			}
		}
	}
	return out
}

// InSync reports whether the target already matches the source for every
// compared category (ignoring removals, which only matter when pruning).
func (d *Diff) InSync(prune bool) bool {
	added, changed, removed := d.Totals()
	if prune {
		return added+changed+removed == 0
	}
	return added+changed == 0
}

// plannedOp is a single reconciliation step.
type plannedOp struct {
	category SyncCategory
	action   string // add | update | delete
	label    string
	// from and to are the entry's compared values before and after the
	// step, where it has them.
	from, to string
	// entry is the item's API path, locked while the step runs.
	entry string
	// key is the item's cross-instance key.
	key string
	run writeFunc
}

// plan builds the ordered list of operations needed to bring the target into
// line with the source. Adds and updates run in applyOrder; deletes (only when
// prune is set) run in reverse so dependants are removed before their groups.
func (d *Diff) plan(prune bool) []plannedOp {
	byCat := make(map[SyncCategory]CategoryDiff, len(d.Categories))
	for _, cd := range d.Categories {
		byCat[cd.Category] = cd
	}

	var ops []plannedOp
	for _, cat := range applyOrder {
		cd, ok := byCat[cat]
		if !ok {
			continue
		}
		for _, it := range cd.added {
			ops = append(ops, plannedOp{category: cat, action: "add", label: it.label, to: it.compare, entry: it.entry, key: it.key, run: it.add})
		}
		for _, it := range cd.changed {
			ops = append(ops, plannedOp{category: cat, action: "update", label: it.label, from: it.before, to: it.compare, entry: it.entry, key: it.key, run: it.update})
		}
	}
	if prune {
		for i := len(applyOrder) - 1; i >= 0; i-- {
			cd, ok := byCat[applyOrder[i]]
			if !ok {
				continue
			}
			for _, it := range cd.removed {
				ops = append(ops, plannedOp{category: applyOrder[i], action: "delete", label: it.label, from: it.compare, entry: it.entry, key: it.key, run: it.delete})
			}
		}
	}
	return ops
}

// PlanStep describes one reconciliation step for display.
type PlanStep struct {
	Category string `json:"category"`
	Action   string `json:"action"`
	Item     string `json:"item"`
	// From and To are the entry's settings before and after the step, such
	// as "enabled=true;comment=…", where the category compares them.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// Plan returns the ordered reconciliation steps for display, without running
// them.
func (d *Diff) Plan(prune bool) []PlanStep {
	ops := d.plan(prune)
	steps := make([]PlanStep, len(ops))
	for i, op := range ops {
		steps[i] = PlanStep{Category: string(op.category), Action: op.action, Item: op.label, From: op.from, To: op.to}
	}
	return steps
}

// Token returns a deterministic confirmation token derived from the planned
// operations. apply re-derives the plan from live config and requires the same
// token, so a token mismatch means the configuration drifted since the plan was
// produced.
//
// It covers each step's values as well as its entry. Built from the entries
// alone, a token stayed valid when an entry's settings changed between plan
// and apply, so apply could write values the plan never showed.
//
// The instance names are quoted: joined bare by "->", which a name may
// contain, east to lab->west and east->lab to west hashed alike.
func (d *Diff) Token(prune bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q->%q;prune=%v\n", d.Source, d.Target, prune)
	for _, op := range d.plan(prune) {
		fmt.Fprintf(&b, "%s|%s|%q|%q|%q\n", op.category, op.action, op.label, op.from, op.to)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])[:16]
}

// OpResult is the outcome of a single applied operation.
type OpResult struct {
	Category string `json:"category"`
	Action   string `json:"action"`
	Item     string `json:"item"`
	Err      string `json:"error,omitempty"`
}

// ApplyResult is the outcome of applying a full plan to the target.
type ApplyResult struct {
	Applied int        `json:"applied"`
	Failed  int        `json:"failed"`
	Ops     []OpResult `json:"ops"`
	// Restarted is set when the sync restarted FTL to apply its changes and
	// FTL came back.
	Restarted bool `json:"restarted,omitempty"`
	// RestartError says why changes that need an FTL restart may not have
	// taken effect.
	RestartError string `json:"restart_error,omitempty"`
}

// ApplyPlan reconciles the target towards the source by running the planned
// operations in order. It continues past individual failures, recording each
// outcome, so a single bad entry does not abort the whole sync. Context
// cancellation stops further operations.
//
// Every CNAME write used to restart FTL, so a sync of several records
// restarted it once per record and sent each next write into the restart
// window, where FTL can apply a change and lose the reply. Now only the last
// such write asks for a restart, and the sync waits for FTL to come back
// before it goes on. If that write fails after earlier ones succeeded, the
// sync asks for the restart separately, since without one those records
// would be saved but not served. A write that lost its reply may have been
// saved, so it counts as needing the restart too.
//
// A group delete is refused, as a failed step, while a rule, list or client
// that stays on the target still belongs to the group, since FTL would take
// it out of the group too. An entry counts as staying unless this sync has
// deleted it, so one whose own delete failed keeps its group.
func ApplyPlan(ctx context.Context, target *Client, d *Diff, prune bool) ApplyResult {
	ops := d.plan(prune)
	res := ApplyResult{Ops: make([]OpResult, 0, len(ops))}

	var cnames []plannedOp
	for _, op := range ops {
		if op.category == CategoryCNAME {
			cnames = append(cnames, op)
		}
	}
	cnamesDone := false
	deleted := map[string]bool{}
	for _, op := range ops {
		if op.category == CategoryCNAME {
			// Every CNAME change goes in one write, at the first of them.
			if !cnamesDone {
				cnamesDone = true
				res.applyCNAMEs(ctx, target, cnames)
			}
			continue
		}
		or := OpResult{Category: string(op.category), Action: op.action, Item: op.label}
		var users []string
		var checkErr error
		if op.category == CategoryGroups && op.action == "delete" {
			// Read now, not at plan time: an entry can join the group
			// between the plan and this step.
			users, checkErr = d.groupMembersNow(ctx, target, op.key, deleted)
		}
		if err := ctx.Err(); err != nil {
			or.Err = err.Error()
			res.Failed++
		} else if checkErr != nil {
			or.Err = fmt.Sprintf("not deleted: could not check which entries still belong to the group: %v", checkErr)
			res.Failed++
		} else if len(users) > 0 {
			or.Err = fmt.Sprintf("not deleted: the group still has members the sync keeps (%s), and Pi-hole would take them out of it with the group", nameSome(users))
			res.Failed++
		} else if err := runLocked(ctx, target, op); err != nil {
			or.Err = err.Error()
			res.Failed++
		} else {
			res.Applied++
			if op.action == "delete" {
				deleted[op.key] = true
			}
		}
		res.Ops = append(res.Ops, or)
	}
	return res
}

// groupMembersNow reads, from the target as it is now, the members of the
// group with key that this sync has not deleted.
func (d *Diff) groupMembersNow(ctx context.Context, target *Client, key string, deleted map[string]bool) ([]string, error) {
	for _, g := range d.removedGroups() {
		if g.key == key {
			users, err := readGroupUsers(ctx, target, []item{g})
			if err != nil {
				return nil, err
			}
			return survivors(users[key], deleted), nil
		}
	}
	return nil, fmt.Errorf("group %s is not in the plan", key)
}

// nameSome joins the first few names, saying how many more there are.
func nameSome(names []string) string {
	const shown = 5
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}

// runLocked runs one planned write, holding the lock on what it changes: the
// list entry, as the update tools lock it, or the config setting for a DNS
// array. A sync write landing between an update's read and its write would
// otherwise be undone by it.
func runLocked(ctx context.Context, target *Client, op plannedOp) error {
	if setting, ok := categorySettings[op.category]; ok {
		defer target.LockSettings(setting)()
	} else if op.entry != "" {
		defer target.LockEntry(op.entry)()
	}
	return op.run(ctx, target, false)
}

// applyCNAMEs makes every CNAME change of a sync in one write of the whole
// setting, which FTL applies or refuses as a unit, and restarts FTL once.
//
// Written one record at a time, a pruning sync that pointed an alias
// somewhere new added the new record first, which FTL refused because
// dnsmasq will not take an alias twice, and then deleted the old one, so the
// alias was gone from both. Now the old record goes and the new one arrives
// in the same write, or, if FTL refuses it, neither changes.
func (r *ApplyResult) applyCNAMEs(ctx context.Context, target *Client, ops []plannedOp) {
	record := func(err error) {
		for _, op := range ops {
			or := OpResult{Category: string(op.category), Action: op.action, Item: op.label}
			if err != nil {
				or.Err = err.Error()
				r.Failed++
			} else {
				r.Applied++
			}
			r.Ops = append(r.Ops, or)
		}
	}
	if err := ctx.Err(); err != nil {
		record(err)
		return
	}

	unlock := target.LockSettings("dns.cnameRecords")
	defer unlock()

	current, err := readDNSValues(ctx, target, "cnameRecords")
	if err != nil {
		record(fmt.Errorf("read the current CNAME records: %w", err))
		return
	}
	drop := map[string]bool{}
	var add []string
	for _, op := range ops {
		switch op.action {
		case "delete":
			drop[op.label] = true
		case "add":
			add = append(add, op.label)
		}
	}
	next := make([]string, 0, len(current)+len(add))
	present := map[string]bool{}
	for _, rec := range current {
		if !drop[rec] && !present[rec] {
			present[rec] = true
			next = append(next, rec)
		}
	}
	for _, rec := range add {
		if !present[rec] {
			present[rec] = true
			next = append(next, rec)
		}
	}

	// Another writer, such as a second sync, may have made these changes
	// while this one waited for the lock. FTL does not restart for a write
	// that changes nothing, so sending one would wait out the restart
	// timeout and report a failure.
	if slices.Equal(next, current) {
		record(nil)
		return
	}

	// Taken once the lock is held: another writer holding it may have
	// restarted FTL meanwhile, and that restart is not this write's.
	sent := time.Now()
	body := map[string]any{"config": map[string]any{"dns": map[string]any{"cnameRecords": next}}}
	err = target.Do(ctx, "PATCH", "/config", body, nil)
	record(err)

	var uncertain *UncertainError
	switch {
	case err == nil:
		// FTL restarts after the write that changed the setting; wait for it.
		r.recordRestart(target.AwaitRestart(ctx, sent))
	case errors.As(err, &uncertain):
		// The reply was lost, so FTL may have saved the records and
		// restarted, or seen nothing. Wait for a restart, and ask for one if
		// none comes: saved without a restart, the records are not served.
		if waitErr := target.AwaitRestart(ctx, sent); waitErr == nil {
			r.recordRestart(nil)
		} else {
			r.restartAfterSync(ctx, target)
		}
	}
}

// readDNSValues reads one of the dns string arrays, requiring it present.
func readDNSValues(ctx context.Context, c *Client, field string) ([]string, error) {
	var resp ConfigResponse
	if err := c.Get(ctx, "/config/dns", &resp); err != nil {
		return nil, err
	}
	dns, _ := resp.Config["dns"].(map[string]any)
	raw, ok := dns[field].([]any)
	if !ok {
		return nil, fmt.Errorf("pi-hole's reply to /config/dns has no dns.%s list", field)
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if str, ok := v.(string); ok {
			out = append(out, str)
		}
	}
	return out, nil
}

// restartAfterSync restarts FTL so that CNAME records the sync saved without
// a restart take effect. It runs even when ctx has been cancelled, since by
// then the records are saved and only the restart is missing, and it is
// bounded by its own timeout instead.
func (r *ApplyResult) restartAfterSync(ctx context.Context, target *Client) {
	wait := target.restartWait
	if wait <= 0 {
		wait = restartWaitTimeout
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*wait)
	defer cancel()

	sent := time.Now()
	if err := target.Post(ctx, "/action/restartdns", nil, nil); err != nil {
		r.RestartError = "Pi-hole saved the CNAME changes but they take effect only after FTL restarts, " +
			"and the request to restart it failed: " + err.Error()
		return
	}
	r.recordRestart(target.AwaitRestart(ctx, sent))
}

func (r *ApplyResult) recordRestart(err error) {
	if err != nil {
		r.RestartError = err.Error()
		return
	}
	r.Restarted = true
}
