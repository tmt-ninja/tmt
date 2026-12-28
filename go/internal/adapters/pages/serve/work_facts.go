package serve

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

const githubBase = "https://github.com/"

var pullPath = regexp.MustCompile(`^([A-Za-z0-9_.][A-Za-z0-9_.-]{0,99})/([A-Za-z0-9_.][A-Za-z0-9_.-]{0,99})/pull/([1-9][0-9]*)$`)
var textPull = regexp.MustCompile(`https://github\.com/[A-Za-z0-9_./-]{1,320}`)
var commitID = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

type pullLink struct{ repo, num string }

func (l pullLink) url() string { return githubBase + l.repo + "/pull/" + l.num }
func parsePull(raw string) (pullLink, bool) {
	path, ok := strings.CutPrefix(raw, githubBase)
	m := pullPath.FindStringSubmatch(path)
	if !ok || m == nil || m[1] == "." || m[1] == ".." || m[2] == "." || m[2] == ".." {
		return pullLink{}, false
	}
	_, err := strconv.ParseUint(m[3], 10, 64)
	return pullLink{m[1] + "/" + m[2], m[3]}, err == nil
}

func pagePulls(parts []pagecheck.WorkPart, blocks object) ([]pullLink, bool) {
	var links []pullLink
	add := func(s string) {
		if len(links) > 20 {
			return
		}
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		if l, ok := parsePull(strings.TrimRight(s, "/")); ok && !slices.Contains(links, l) {
			links = append(links, l)
		}
	}
	text := func(s string) {
		for _, u := range textPull.FindAllString(s, -1) {
			add(strings.TrimRight(u, "."))
		}
	}
	for _, p := range parts {
		add(p.Href)
	}
	for _, p := range parts {
		text(p.Text)
	}
	var visit func(any)
	visit = func(v any) {
		switch m := v.(type) {
		case object:
			if m["mark"] == "link" {
				if href, ok := m["value"].(string); ok {
					add(href)
				}
			}
			if line, ok := m["s"].(string); ok {
				text(line)
			}
			for _, key := range slices.Sorted(maps.Keys(m)) {
				visit(m[key])
			}
		case []any:
			for _, item := range m {
				visit(item)
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(blocks)) {
		b, _ := blocks[id].(object)
		if !pageschema.BlockHidden(blocks, id) {
			visit(b["text"])
			visit(b["cells"])
		}
	}
	if len(links) > 20 {
		return nil, false
	}
	return links, true
}

// gh receives only fixed operations with parsed arguments. Keep credentials
// in the user's gh configuration and never inherit token variables.
func githubRead(ctx context.Context, dst any, args ...string) bool {
	exe, ok := invoke.FindExecutable("gh", os.Getenv("PATH"))
	if !ok || ctx.Err() != nil {
		return false
	}
	if args[0] == "api" {
		args = slices.Insert(args, 1, "--hostname", "github.com")
	}
	env := invoke.Environment{Kind: invoke.ClearAllowlist, Names: []string{"HOME", "PATH", "XDG_CONFIG_HOME", "GH_CONFIG_DIR", "TMPDIR", "LANG", "LC_ALL", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"}}
	out, fail := invoke.Run(invoke.Request{Program: exe, Args: args, MaxStreamBytes: 64 << 10, Deadline: time.Now().Add(5 * time.Second), Launch: invoke.LaunchOptions{Environment: env}}, func() bool { return ctx.Err() != nil })
	return fail == nil && out.Status.Success() && ctx.Err() == nil && json.Unmarshal(out.Stdout, dst) == nil
}

type pullObservation struct {
	State    string  `json:"state"`
	Checks   *string `json:"checks"`
	Released *bool   `json:"released"`
	Tag      *string `json:"tag"`
	Observed int64   `json:"observedAtMs"`
}
type workReader struct {
	mu       sync.Mutex
	pulls    map[string]cachedPull
	searches map[string]titleSearch
	releases map[string]releaseRead
}
type cachedPull struct {
	at   time.Time
	fact *pullObservation
}
type titleSearch struct {
	at    time.Time
	links []pullLink
	state string
}

func (r *workReader) observe(ctx context.Context, l pullLink, prefix string) *pullObservation {
	key := l.url() + "\x00" + prefix
	if hit, ok := r.pulls[key]; ok && time.Since(hit.at) < time.Minute {
		return hit.fact
	}
	fact := r.readPull(ctx, l, prefix)
	if ctx.Err() == nil {
		if r.pulls == nil || len(r.pulls) >= 1024 {
			r.pulls = map[string]cachedPull{}
		}
		r.pulls[key] = cachedPull{time.Now(), fact}
	}
	return fact
}

func (r *workReader) readPull(ctx context.Context, l pullLink, prefix string) *pullObservation {
	const query = "query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){state mergeCommit{oid} commits(last:1){nodes{commit{statusCheckRollup{state}}}}}}}"
	var response struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					State       string
					MergeCommit struct{ OID string }
					Commits     struct {
						Nodes []struct {
							Commit struct{ StatusCheckRollup struct{ State string } }
						}
					}
				}
			}
		}
	}
	owner, repo, _ := strings.Cut(l.repo, "/")
	if !githubRead(ctx, &response, "api", "graphql", "-f", "query="+query, "-f", "owner="+owner, "-f", "repo="+repo, "-F", "number="+l.num) {
		return nil
	}
	pr := response.Data.Repository.PullRequest
	switch pr.State {
	case "OPEN", "CLOSED", "MERGED":
	default:
		return nil
	}
	f := &pullObservation{State: strings.ToLower(pr.State), Observed: time.Now().UnixMilli()}
	if len(pr.Commits.Nodes) > 0 {
		check := pr.Commits.Nodes[0].Commit.StatusCheckRollup.State
		switch check {
		case "SUCCESS", "FAILURE", "PENDING", "ERROR", "EXPECTED":
			f.Checks = &check
		}
	}
	if pr.State != "MERGED" {
		return f
	}
	if !commitID.MatchString(pr.MergeCommit.OID) {
		return nil
	}
	release := r.releaseTags(ctx, l.repo)
	f.Observed = release.at.UnixMilli()
	if len(release.tags) == 0 {
		return f
	}
	released := false
	compared := 0
	for _, tag := range release.tags {
		if !strings.HasPrefix(tag, prefix) {
			continue
		}
		if compared == 10 {
			break
		}
		compared++
		var result struct{ Status string }
		path := "repos/" + l.repo + "/compare/" + url.PathEscape(tag) + "..." + pr.MergeCommit.OID
		if !githubRead(ctx, &result, "api", path, "--jq", "{status:.status}") {
			return f
		}
		switch result.Status {
		case "behind", "identical":
			released = true
			f.Tag = &tag
		case "ahead", "diverged":
			continue
		default:
			return f
		}
		break
	}
	f.Released = &released
	return f
}

type releaseRead struct {
	at   time.Time
	tags []string
}

func (r *workReader) releaseTags(ctx context.Context, repo string) releaseRead {
	if hit, ok := r.releases[repo]; ok && time.Since(hit.at) < 5*time.Minute {
		return hit
	}
	if r.releases == nil {
		r.releases = map[string]releaseRead{}
	}
	if len(r.releases) >= 128 {
		for name, hit := range r.releases {
			if time.Since(hit.at) >= 5*time.Minute {
				delete(r.releases, name)
			}
		}
		if len(r.releases) >= 128 {
			return releaseRead{at: time.Now()}
		}
	}
	var tags []string
	valid := githubRead(ctx, &tags, "api", "repos/"+repo+"/releases?per_page=100", "--jq", "[.[] | select(.draft == false) | .tag_name]") && len(tags) <= 100
	for _, tag := range tags {
		if tag == "" || len(tag) > 256 || strings.IndexFunc(tag, unicode.IsControl) >= 0 {
			valid = false
			break
		}
	}
	if !valid {
		tags = nil
	}
	result := releaseRead{time.Now(), tags}
	if ctx.Err() == nil {
		r.releases[repo] = result
	}
	return result
}

var titleToken = regexp.MustCompile(`[a-zA-Z0-9_-]+`)

func (r *workReader) discover(ctx context.Context, repo, num string) titleSearch {
	key := repo + "\x00" + num
	if hit, ok := r.searches[key]; ok && time.Since(hit.at) < time.Minute {
		return hit
	}
	result := titleSearch{at: time.Now(), state: "unknown"}
	var rows []struct {
		Number int64
		Title  *string
	}
	if githubRead(ctx, &rows, "pr", "list", "--repo", "github.com/"+repo, "--state", "all", "--limit", "21", "--json", "number,title", "--search", strconv.Quote(num)+" in:title") && rows != nil && len(rows) <= 21 {
		result.state = "complete"
		if len(rows) > 20 {
			result.state = "partial"
			rows = rows[:20]
		}
		for _, row := range rows {
			if row.Number <= 0 || row.Title == nil {
				result.state = "partial"
				continue
			}
			for _, token := range titleToken.FindAllString(*row.Title, -1) {
				if strings.EqualFold(token, num) {
					result.links = append(result.links, pullLink{repo, strconv.FormatInt(row.Number, 10)})
					break
				}
			}
		}
	}
	if r.searches == nil || len(r.searches) >= 1024 {
		r.searches = map[string]titleSearch{}
	}
	r.searches[key] = result
	return result
}

type workRequest struct {
	Page      string `json:"pageId"`
	Block     string `json:"blockId,omitempty"`
	Exclusion *struct {
		URL    string `json:"url"`
		Ignore *bool  `json:"ignore"`
	} `json:"exclusion,omitempty"`
}

func (s *Server) workRow(ctx context.Context, id string) (spacestore.CatalogPage, spacestore.WorkSource, error) {
	c, err := s.Catalog(ctx)
	if err == nil {
		for _, row := range c.Pages {
			if row.ID == id && !row.Archived {
				src, err := s.owner.Store.WorkSource(ctx, id)
				return row, src, err
			}
		}
		err = spacestore.ErrDenied
	}
	return spacestore.CatalogPage{}, spacestore.WorkSource{}, err
}

func (s *Server) workFacts(ctx context.Context, device spacestore.DeviceContext, body []byte) (any, error) {
	var req workRequest
	if strict(body, &req) != nil || !pagemodel.ValidGeneratedID(req.Page) || req.Block != "" && !pagemodel.ValidGeneratedID(req.Block) {
		return nil, spacestore.ErrInvalid
	}
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0); err != nil {
		return nil, err
	}
	row, src, err := s.workRow(ctx, req.Page)
	if err != nil {
		return nil, err
	}
	out := object{"pageId": row.ID, "known": false, "pulls": []any{}, "state": "unknown", "activity": nil, "asOfMs": time.Now().UnixMilli(), "lastActivityAtMs": row.Updated}
	v, err := s.owner.Read(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if v.Revision != row.Revision {
		return nil, spacestore.ErrConflict
	}
	meta, _ := v.Content["meta"].(object)
	blocks, _ := v.Content["blocks"].(object)
	source, _ := v.Content["html"].(string)
	if meta["pageType"] == "shell" {
		return out, nil
	}
	item, num := row.ID, row.WorkNumber
	if req.Block != "" {
		b, _ := blocks[req.Block].(object)
		if b["type"] != "todo" || pageschema.BlockHidden(blocks, req.Block) {
			return nil, spacestore.ErrDenied
		}
		item += ":" + req.Block
		ids, err := s.owner.Store.TodoNumbers(ctx, s.owner.Key, row.ID, []string{req.Block})
		if err != nil {
			return nil, err
		}
		num = ids[req.Block]
		blocks = object{req.Block: b}
		source = ""
	}
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		return out, nil
	}
	links, known := pagePulls(parts, blocks)
	if !known {
		return out, nil
	}
	// A save can still hold the writer after its receipt. Only registered
	// questions can bind answers. Keep the busy refusal for exclusion edits.
	registry, _ := meta["questions"].([]any)
	var states []any
	if len(registry) > 0 || req.Exclusion != nil {
		if !s.writer.TryLock() {
			if req.Exclusion != nil {
				return nil, ErrUnavailable
			}
			return out, nil
		}
		states, err = s.owner.QuestionStates(ctx, v, true)
		s.writer.Unlock()
		if err != nil {
			return nil, err
		}
	}
	waiting := openQuestions(v, states) > 0
	if meta["pageType"] != "blocks" {
		if len(registry) == 0 {
			states = nil
		}
		var summary struct{ Waiting bool }
		if json.Unmarshal(htmlSummary(v, states), &summary) != nil {
			return out, nil
		}
		waiting = summary.Waiting
	}
	done, total := workCounts(parts, blocks)
	var activity *observation
	if owner := pageschema.PageOwner(meta); owner != nil {
		if id, _ := owner["id"].(string); id != "" {
			if s.activity.refresh.TryLock() {
				s.refreshActivity(ctx, []string{id})
				s.activity.refresh.Unlock()
			}
			s.activity.mu.Lock()
			obs, ok := s.activity.rows[id]
			s.activity.mu.Unlock()
			if !ok {
				obs = observation{State: "unknown", Observed: time.Now().UnixMilli()}
			}
			activity = &obs
		}
	}
	if !s.facts.mu.TryLock() {
		if req.Exclusion != nil {
			return nil, ErrUnavailable
		}
		return out, nil
	}
	defer s.facts.mu.Unlock()
	read, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pulls, facts, err := s.readWorkPulls(read, item, num, src, links, out, req)
	if err != nil {
		return nil, err
	}
	current, settings, err := s.workRow(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if current.Fingerprint != row.Fingerprint || current.WorkNumber != row.WorkNumber || settings != src {
		return nil, spacestore.ErrConflict
	}
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0); err != nil {
		return nil, err
	}
	reason, _ := meta["blocked"].(string)
	state := func(needs bool) string { return workState(done, total, reason != "", needs, facts, activity) }
	out["known"], out["pulls"], out["state"], out["activity"], out["asOfMs"] = true, pulls, state(waiting), activity, time.Now().UnixMilli()
	if meta["pageType"] == "blocks" && req.Block == "" && waiting && state(false) != out["state"] {
		out["ownState"] = state(false)
	}
	if meta["pageType"] != "blocks" {
		observed := map[pullLink]*pullObservation{}
		for i, l := range links {
			observed[l] = facts[i]
		}
		addHTMLSections(out, parts, states, observed)
	}
	// The CLI uses the observation only while its source fingerprint matches.
	_ = s.owner.Store.RememberWorkStatus(ctx, item, row.Fingerprint, out)
	return out, nil
}

func (s *Server) readWorkPulls(ctx context.Context, item, num string, src spacestore.WorkSource, links []pullLink, out object, req workRequest) ([]object, []*pullObservation, error) {
	repo := src.Repository
	explicit := len(links)
	ignored := []string{}
	discovery := "unconfigured"
	var change int64
	var ignore bool
	if e := req.Exclusion; e != nil {
		l, ok := parsePull(e.URL)
		if !ok || num == "" || !strings.EqualFold(repo, l.repo) || e.Ignore == nil {
			return nil, nil, spacestore.ErrInvalid
		}
		n, err := strconv.ParseInt(l.num, 10, 64)
		if err != nil {
			return nil, nil, spacestore.ErrInvalid
		}
		change, ignore = n, *e.Ignore
	}
	if repo != "" && num != "" {
		if _, ok := parsePull(githubBase + repo + "/pull/1"); !ok {
			return nil, nil, spacestore.ErrInvalid
		}
		ids, err := s.owner.Store.TitleExclusions(ctx, item, repo, change, ignore)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range ids {
			ignored = append(ignored, pullLink{repo, strconv.FormatInt(id, 10)}.url())
		}
		search := s.facts.discover(ctx, repo, num)
		discovery = search.state
		for _, l := range search.links {
			if slices.Contains(ignored, l.url()) || slices.ContainsFunc(links, func(p pullLink) bool { return p.num == l.num && strings.EqualFold(p.repo, l.repo) }) {
				continue
			}
			if len(links) == 20 {
				discovery = "partial"
				break
			}
			links = append(links, l)
		}
	}
	if num != "" {
		out["titleDiscovery"] = object{"number": num, "state": discovery, "ignored": ignored, "explicitCount": explicit}
	}
	pulls := []object{}
	var facts []*pullObservation
	for i, l := range links {
		fact := s.facts.observe(ctx, l, src.Prefix)
		pulls = append(pulls, object{"url": l.url(), "fact": fact})
		if i >= explicit && discovery != "complete" && fact != nil && fact.State == "merged" {
			fact = nil
		}
		facts = append(facts, fact)
	}
	if len(links) > explicit && discovery != "complete" {
		facts = append(facts, nil)
	}
	return pulls, facts, nil
}

func workCounts(parts []pagecheck.WorkPart, blocks object) (int, int) {
	done, total := 0, 0
	for _, part := range parts {
		if part.Task {
			total++
			if part.Checked {
				done++
			}
		}
	}
	for id, raw := range blocks {
		b, _ := raw.(object)
		if b["type"] != "todo" || pageschema.BlockHidden(blocks, id) {
			continue
		}
		total++
		if props, _ := b["props"].(object); props["checked"] == true {
			done++
		}
	}
	return done, total
}

func orderCompleted(v *page.View, cached json.RawMessage) bool {
	if state := statusState(cached); state != "" {
		return state == "done"
	}
	return foldCompleted(v)
}

func statusState(cached json.RawMessage) string {
	var status struct{ State string }
	if json.Unmarshal(cached, &status) != nil {
		return ""
	}
	return status.State
}

// foldCompleted is what a page's content alone says of it.
func foldCompleted(v *page.View) bool {
	source, _ := v.Content["html"].(string)
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		return false
	}
	blocks, _ := v.Content["blocks"].(object)
	links, known := pagePulls(parts, blocks)
	if !known || len(links) != 0 {
		return false
	}
	done, total := workCounts(parts, blocks)
	return workState(done, total, false, false, nil, nil) == "done"
}

func workState(done, total int, blocked, needs bool, facts []*pullObservation, activity *observation) string {
	complete, open, unreleased, unknown := false, false, false, false
	for _, f := range facts {
		switch {
		case f == nil:
			unknown = true
		case f.State == "open":
			open = true
		case f.State == "closed":
			continue
		case f.Released == nil:
			unknown = true
		case !*f.Released:
			unreleased = true
		default:
			complete = true
		}
	}
	switch {
	case done == total && (total > 0 || complete) && !open && !unreleased && !unknown:
		return "done"
	case blocked:
		return "blocked"
	case needs || activity != nil && activity.State == "waiting":
		return "needs-you"
	case open:
		return "waiting-ci"
	case unreleased:
		return "waiting-release"
	case unknown:
		return "unknown"
	case activity != nil && activity.State == "unknown":
		return "unknown"
	case activity != nil && activity.State == "working":
		const stall = 30 * time.Minute
		if age := time.Since(time.UnixMilli(activity.Observed)); age < 0 || age >= stall {
			return "unknown"
		}
		if activity.Last != nil && time.Since(time.UnixMilli(int64(*activity.Last))) >= stall {
			return "possibly-stalled"
		}
		return "working"
	}
	return "discussing"
}

const projectSettingPath = local + "project-setting"

type ProjectSetting struct {
	Space  string   `json:"spaceId"`
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Value  string   `json:"value"`
	Page   string   `json:"pageId,omitempty"`
	Names  []string `json:"names"`
}

func (s *Server) setProject(ctx context.Context, change ProjectSetting) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	if change.Space != s.owner.Key.SpaceID() {
		return spacestore.ErrDenied
	}
	if change.Names != nil {
		if change.Value != "" || change.Name != "" {
			return spacestore.ErrInvalid
		}
		switch change.Action {
		case "pins":
			if change.Page == "" {
				return s.owner.Store.SetProjectPins(ctx, change.Names)
			}
		case "membership":
			if pagemodel.ValidGeneratedID(change.Page) {
				return s.owner.Store.SetProjects(ctx, []spacestore.ProjectChange{{Page: change.Page, Projects: change.Names}})
			}
		}
		return spacestore.ErrInvalid
	}
	if change.Page != "" {
		return spacestore.ErrInvalid
	}
	return s.owner.Store.SetProject(ctx, change.Name, change.Action, change.Value)
}

func SetProject(ctx context.Context, root, exe string, change ProjectSetting) error {
	s, err := openOwner(ctx, root, exe, false)
	if err == nil {
		defer s.release()
		return s.setProject(ctx, change)
	}
	if !errors.Is(err, spacestore.ErrAlreadyServing) {
		return err
	}
	raw, err := json.Marshal(change)
	if err != nil {
		return err
	}
	code, data, err := Post(ctx, root, projectSettingPath, raw)
	if err != nil {
		return err
	}
	switch code {
	case 200:
		var got ProjectSetting
		if strict(data, &got) == nil && reflect.DeepEqual(got, change) {
			return nil
		}
	case 400:
		return spacestore.ErrInvalid
	case 403:
		return spacestore.ErrDenied
	case 404:
		return spacestore.ErrProjectNotFound
	case 409:
		var e struct {
			Code string `json:"code"`
		}
		if strict(data, &e) == nil && e.Code == spacestore.ErrPrefixIssued.Error() {
			return spacestore.ErrPrefixIssued
		}
		return spacestore.ErrConflict
	case 413:
		return spacestore.ErrCapacity
	}
	return ErrUnavailable
}
