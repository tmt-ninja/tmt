package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func (a *app) runRankings() int {
	core, err := discoverCore()
	var document *Object
	if err == nil {
		reader := core.BoardReader()
		document, err = readRankings(reader)
		if closeErr := reader.CloseReader(); closeErr != nil {
			err = closeErr
		}
	}
	return a.finish(document, err, func(clistyle.Terminal) string { return rankingsText(document) })
}

// Use the global roster, including the pool, once per identity. Avoid opening a
// board session's observers, sampling terminal footers or updating limit files.
func readRankings(core *Core) (*Object, *SquadError) {
	api := core.BoardAPI()
	config, err := LoadBoardConfig(api)
	if err != nil {
		return nil, err
	}
	prefs, err := config.WorkspacePreferences()
	if err != nil {
		return nil, err
	}
	listed, err := api.API("board.members", Obj())
	if err != nil {
		return nil, err
	}
	snapshot := snapshotFromAcquired(nil, &acquired{}, listed)
	if !snapshot.Roster.complete() {
		return nil, unavailable("Incomplete board roster.")
	}
	snapshot.Preferences = prefs
	home := &boardHome{workspace: snapshot}
	a := &boardApp{view: &boardView{home: home}}
	sampler := newLimitSampler(cacheDirectory("limits"))
	accounts, ok := sampler.readAccounts(core)
	if !ok {
		return nil, unavailable("Could not read provider accounts.")
	}
	a.limits = loadLimits(sampler.directory).standings(listed, accounts, orderedLimits(listed, accounts))
	ids := snapshot.Roster.memberIDs()
	now := nowMS()
	if a.liveWindow() > liveHourMS {
		rows, _, ok := readActivitySeries(ids, a.liveWindow(), api.APIWithin)
		if !ok {
			return nil, unavailable("Could not read retained usage.")
		}
		now = nowMS()
		a.holdActivitySeries(rows, now)
	} else {
		settings, err := config.TokenRate("")
		if err != nil {
			return nil, err
		}
		input := rateInput{names: map[string]string{}, resumes: map[string]any{}}
		for _, id := range ids {
			input.names[id] = snapshot.Roster.Members[id].Name
			input.resumes[id] = Path(snapshot.Rows[memberTarget(nil, id)], "resume")
		}
		seeds, ok := readLiveHistory(ids, now/rateSlotMS*rateSlotMS, api.APIWithin)
		if !ok {
			return nil, unavailable("Could not read recent usage.")
		}
		a.history.meter = newBoardMeter(settings, input, now)
		a.history.meter.seed(input, seeds, now, true)
	}
	return a.rankingsDocument(a.liveUsageAt(now)), nil
}

func (a *boardApp) rankingsDocument(u liveUsage) *Object {
	coverage := Obj("reporting", Num(len(u.rows)), "expected", Num(u.expected), "partial", u.partial)
	providers, agents := []any{}, []any{}
	for _, p := range u.providers {
		var tokens any
		if u.providerMeasured(p) {
			tokens = Num(p.tokens)
		}
		providers = append(providers, Obj("id", p.id, "name", singleLine(p.label()), "tokens", tokens))
	}
	for _, id := range u.leaders {
		agents = append(agents, Obj("id", id, "name", singleLine(a.snapshot().Roster.Members[id].Name), "tokens", Num(u.rows[id].tokens)))
	}
	return Obj("window", a.liveWindowLabel(), "coverage", coverage, "providers", providers, "agents", agents)
}

func rankingsText(doc *Object) string {
	var out strings.Builder
	coverage := doc.Get("coverage")
	fmt.Fprintf(&out, "%s · %v/%v reporting", doc.Get("window"), Path(coverage, "reporting"), Path(coverage, "expected"))
	if Path(coverage, "partial") == true {
		out.WriteString(" · partial")
	}
	for _, section := range []string{"Providers", "Agents"} {
		fmt.Fprintf(&out, "\n%s · tokens\n", section)
		rows, _ := Arr(doc.Get(strings.ToLower(section)))
		if len(rows) == 0 {
			out.WriteString("—\n")
		}
		for i, row := range rows {
			tokens := Path(row, "tokens")
			if tokens == nil {
				tokens = "—"
			}
			fmt.Fprintf(&out, "%d. %s  %v\n", i+1, Path(row, "name"), tokens)
		}
	}
	return out.String()
}
