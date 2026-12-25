package repos

import (
	"context"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// What this machine does of each repository another machine names: here,
// something else, gone here, gone there, approved or not, one inside
// another, tried (design 83, "What the other machine does").
func TestChoose(t *testing.T) {
	root := t.TempDir()
	here := repoAt(t, root, "here/api")
	plainGit(t, here, "remote", "add", "origin", "https://github.com/example-org/api.git")
	other := repoAt(t, root, "here/other")
	plainGit(t, other, "remote", "add", "origin", "https://github.com/example-org/not-x")
	kept := repoAt(t, root, "kept/here")
	plainGit(t, kept, "remote", "add", "origin", "https://github.com/example-org/k")
	url := func(owner, name string) string { return Remote{Owner: owner, Name: name}.URL() }
	theirs := Record{Machine: machineA, At: 100, Repos: []Repo{
		{Path: "here/api", URL: url("example-org", "api"), By: ByOwner},
		{Path: "here/other", URL: url("example-org", "x"), By: ByOwner},
		{Path: "free/approved", URL: url("Approved-Org", "y"), By: ByOwner},
		{Path: "free/waiting", URL: url("waiting-org", "z"), By: ByOwner},
		{Path: "gone/mine", URL: url("example-org", "g"), By: ByOwner},
		{Path: "norem", Remote: RemoteNone, By: ByOwner},
		{Path: "outer", URL: url("approved-org", "outer"), By: ByOwner},
		{Path: "outer/inner", URL: url("approved-org", "inner"), By: ByOwner},
		{Path: "tried/access", URL: url("approved-org", "t"), By: ByOwner},
		{Path: "clash", URL: url("example-org", "c1"), By: ByOwner},
	}, Gone: []Gone{{Path: "kept/here", URL: url("example-org", "k"), At: 90}, {Path: "nothing/here", URL: url("example-org", "n"), At: 90}}}
	third := Record{Machine: "ffffffffffffffffffffffffffffffff", At: 50, Repos: []Repo{{Path: "clash", URL: url("example-org", "c2"), By: ByOwner}}}
	st := State{Format: stateFormat, Gone: []Gone{{Path: "gone/mine", URL: url("example-org", "g"), At: 80}},
		Tries: map[string]Try{workspace.Fold("tried/access"): {Kind: FailAccess, At: time.Now().Unix(), Count: 1}}}
	st.Approve("approved-org", "an-account", 1)
	c := Chooser{Looker: Looker{Root: root, Git: scanGit(t)}, State: st, Now: time.Now()}
	got := map[string]Kind{}
	for _, ch := range c.Choose(context.Background(), []Record{theirs, third}) {
		got[ch.Repo.Path] = ch.Kind
		if ch.Kind == ToClone && ch.Owner.Account != "an-account" {
			t.Errorf("%s is to be cloned as %q", ch.Repo.Path, ch.Owner.Account)
		}
	}
	want := map[string]Kind{
		"here/api": HereAlready, "here/other": Taken, "free/approved": ToClone, "free/waiting": Waiting,
		"gone/mine": GoneHere, "norem": NoURL, "outer": ToClone, "outer/inner": Outer, "tried/access": Tried,
		"clash": Taken, "kept/here": GoneThere,
	}
	for p, k := range want {
		if got[p] != k {
			t.Errorf("%s is %v, not %v", p, got[p], k)
		}
	}
	if len(got) != len(want) {
		t.Errorf("chosen: %v", got)
	}
	// In the owner's console, a clone that failed is tried again.
	c.Console = true
	for _, ch := range c.Choose(context.Background(), []Record{theirs}) {
		if ch.Repo.Path == "tried/access" && ch.Kind != ToClone {
			t.Errorf("in the console a refused clone is %v", ch.Kind)
		}
	}
}

// A scan's findings make the state: what was known and is not found is gone,
// only when the scan was whole and reached it.
func TestStateTookAScan(t *testing.T) {
	known := []Repo{{Path: "a", URL: "https://github.com/o/a", By: ByOwner}, {Path: "b", URL: "https://github.com/o/b", By: ByRuki},
		{Path: "far/c", URL: "https://github.com/o/c", By: ByOwner}}
	st := State{Known: known}
	st.Took(Scanned{Complete: false, Repos: []Repo{{Path: "a", URL: "https://github.com/o/a", By: ByOwner}}}, 10, nil)
	if len(st.Known) != 3 || len(st.Gone) != 0 {
		t.Fatalf("a scan cut took %d known, %d gone", len(st.Known), len(st.Gone))
	}
	st.Took(Scanned{Complete: true, Unreached: []string{"far"}, Repos: []Repo{{Path: "a", URL: "https://github.com/o/a", By: ByOwner},
		{Path: "b", URL: "https://github.com/o/b", By: ByOwner}}}, 20, nil)
	if len(st.Known) != 3 || len(st.Gone) != 0 {
		t.Fatalf("one below a folder not reached is taken for gone: %+v %+v", st.Known, st.Gone)
	}
	if k, _ := st.known("b"); k.By != ByRuki {
		t.Errorf("a clone of this program's, found again, is %+v", k)
	}
	st.Took(Scanned{Complete: true, Repos: []Repo{{Path: "b", URL: "https://github.com/o/b", By: ByOwner}}}, 30, nil)
	if !st.goneHere("a") || !st.goneHere("FAR/C") || st.goneHere("b") || len(st.Known) != 1 {
		t.Fatalf("after a whole scan, known %+v, gone %+v", st.Known, st.Gone)
	}
	if g := st.Gone[0]; g.Path != "a" || g.URL != "https://github.com/o/a" || g.At != 30 {
		t.Errorf("the gone one is kept as %+v", g)
	}
	st.Took(Scanned{Complete: true, Repos: []Repo{{Path: "a", URL: "https://github.com/o/a", By: ByOwner}, {Path: "b", URL: "https://github.com/o/b"}}}, 40, nil)
	if st.goneHere("a") {
		t.Error("one found again is still gone")
	}
}

func TestFailures(t *testing.T) {
	for said, want := range map[string]Failure{
		"fatal: could not read Password for 'https://a@github.com': terminal prompts disabled":         FailAccess,
		"remote: Repository not found.\nfatal: repository 'https://github.com/o/r.git/' not found":     FailAccess,
		"fatal: unable to access 'https://github.com/o/r.git/': The requested URL returned error: 403": FailAccess,
		"remote: The 'o' organization has enabled or enforced SAML SSO.":                               FailSSO,
		"fatal: unable to access 'https://github.com/o/r.git/': Could not resolve host: github.com":    FailNetwork,
		"error: RPC failed; curl 56 Recv failure: Connection was reset\nfatal: early EOF":              FailNetwork,
		"fatal: something else": FailOther,
	} {
		if got := classify(said, false); got != want {
			t.Errorf("%q is %v, not %v", said, got, want)
		}
	}
	if classify("", true) != FailTime {
		t.Error("a clone ended at its time is not a time out")
	}
	now := time.Now()
	try := func(k Failure, ago time.Duration, count int) Try {
		return Try{Kind: k, At: now.Add(-ago).Unix(), Count: count}
	}
	for name, c := range map[string]struct {
		t    Try
		want bool
	}{
		"the network, just now":       {try(FailNetwork, time.Minute, 1), false},
		"the network, an hour ago":    {try(FailNetwork, 61*time.Minute, 1), true},
		"the network, often":          {try(FailNetwork, 3*time.Hour, 4), false},
		"the network, often, a day":   {try(FailNetwork, 25*time.Hour, 9), true},
		"no account":                  {try(FailAccess, 48*time.Hour, 1), false},
		"single sign-on":              {try(FailSSO, 48*time.Hour, 1), false},
		"a path":                      {try(FailPath, 48*time.Hour, 1), false},
		"a checkout":                  {try(FailCheckout, 48*time.Hour, 1), false},
		"the disk":                    {try(FailDisk, time.Minute, 7), true},
		"the time, once":              {try(FailTime, 2*time.Hour, 1), true},
		"the time, twice":             {try(FailTime, 48*time.Hour, 2), false},
		"something else, an hour ago": {try(FailOther, 2*time.Hour, 1), true},
	} {
		if got := c.t.again(now); got != c.want {
			t.Errorf("%s: tried again %v", name, got)
		}
	}
}
