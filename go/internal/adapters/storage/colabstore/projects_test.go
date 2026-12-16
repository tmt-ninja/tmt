package colabstore

import (
	"errors"
	"testing"
)

func TestProjectSettingsKeepIssuedNumbersAndClearRelatedWork(t *testing.T) {
	s, _ := fixtureStore(t)
	ctx := t.Context()
	set := func(action, value string) {
		t.Helper()
		if err := s.SetProject(ctx, "Launch", action, value); err != nil {
			t.Fatal(err)
		}
	}
	set("create", "")
	set("prefix", "REL")
	for _, q := range []string{
		"INSERT INTO page_projects(page,project) VALUES('page','Launch')",
		"INSERT INTO work_numbers(item,prefix,n) VALUES('page','REL',1)",
		"INSERT INTO work_status_cache(page,fingerprint,value) VALUES('page','a','{}'),('page:block','b','{}'),('other:block','c','{}')",
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	set("prefix", "REL")
	if err := s.SetProject(ctx, "Launch", "prefix", "NEW"); !errors.Is(err, ErrPrefixIssued) {
		t.Fatal(err)
	}
	assertCount(t, s, "SELECT count(*) FROM project_meta WHERE name='Launch' AND prefix='REL'", 1)
	assertCount(t, s, "SELECT count(*) FROM work_counters WHERE prefix='NEW'", 0)
	set("repo", "team/app")
	assertCount(t, s, "SELECT count(*) FROM work_status_cache", 1)
	assertCount(t, s, "SELECT count(*) FROM work_status_cache WHERE page='other:block'", 1)
}
