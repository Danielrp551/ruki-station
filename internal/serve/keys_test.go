package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
)

var secretForm = regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){5}$`)

// A key made is taken, listed by its name, and its secret, in groups easy
// to type, opens only for it; taken away, it is refused from the next call
// on, with nothing restarted.
func TestAKeyIsMadeListedAndTakenAway(t *testing.T) {
	t.Parallel()
	keys := OpenKeys(filepath.Join(t.TempDir(), "keys"))
	if list, err := keys.List(); err != nil || len(list) != 0 {
		t.Fatalf("no keys yet: %v, %v", list, err)
	}
	laptop, laptopSecret, err := keys.Add("laptop")
	if err != nil {
		t.Fatal(err)
	}
	pc, pcSecret, err := keys.Add("pc-2")
	if err != nil {
		t.Fatal(err)
	}
	for id, secret := range map[string]string{laptop: laptopSecret, pc: pcSecret} {
		if !keyID.MatchString(id) || !secretForm.MatchString(secret) {
			t.Errorf("key %q with secret %q", id, secret)
		}
		if got, ok := keys.Secret(id); !ok || got != secret {
			t.Errorf("Secret(%s) = %q, %v", id, got, ok)
		}
	}
	if laptopSecret == pcSecret || laptop == pc {
		t.Fatal("two keys alike")
	}
	if list, err := keys.List(); err != nil || len(list) != 2 || list[0] != (Key{laptop, "laptop"}) || list[1] != (Key{pc, "pc-2"}) {
		t.Errorf("List = %v, %v", list, err)
	}
	if err := keys.Remove(laptop); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys.Secret(laptop); ok {
		t.Error("a key taken away is still taken")
	}
	if got, ok := keys.Secret(pc); !ok || got != pcSecret {
		t.Error("taking a key away took another")
	}
	if err := keys.Remove(laptop); err == nil {
		t.Error("a key removed twice")
	}
}

// A key removed by another process, as `serve key remove` while the server
// runs, is refused from the next call on, though its secret was cached.
func TestAKeyRemovedElsewhereIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "keys")
	server, other := OpenKeys(dir), OpenKeys(dir)
	id, _, err := other.Add("laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := server.Secret(id); !ok {
		t.Fatal("a key added elsewhere is not seen")
	}
	if err := other.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := server.Secret(id); ok {
		t.Error("a key removed elsewhere is still taken")
	}
}

// A key's file changed is opened again, not served from the cache.
func TestAKeyChangedIsOpenedAgain(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "keys")
	keys := OpenKeys(dir)
	id, secret, err := keys.Add("laptop")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := keys.Secret(id); got != secret {
		t.Fatal("the key's own secret")
	}
	data, _ := json.Marshal(keyFile{Name: "laptop", Secret: "another-secret-entirely"})
	path := filepath.Join(dir, id+".key")
	if err := identity.SaveSecret(path, keyPurpose, data); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if got, ok := keys.Secret(id); !ok || got != "another-secret-entirely" {
		t.Errorf("after the file changed, Secret = %q, %v", got, ok)
	}
}

// An id that is not a key's is never looked for on the disk: it comes from
// whoever sent a request.
func TestAnIdOutsideTheGrammarIsNotLookedFor(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "keys")
	keys := OpenKeys(dir)
	if _, _, err := keys.Add("laptop"); err != nil {
		t.Fatal(err)
	}
	// A real key's file one folder up, reachable by a path an id could name.
	id, secret, err := OpenKeys(root).Add("outside")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../" + id, `..\` + id, id + "/", "", "RUKI", strings.ToLower(id), id + "A", "ruki" + id[4:]} {
		if got, ok := keys.Secret(bad); ok || got == secret {
			t.Errorf("Secret(%q) was found", bad)
		}
		if err := keys.Remove(bad); err == nil {
			t.Errorf("Remove(%q) removed something", bad)
		}
	}
	if _, ok := OpenKeys(root).Secret(id); !ok {
		t.Error("the key outside was removed")
	}
}

// A name says which machine a key is for, in a grammar of its own; and a
// file that is not a key's is never taken for one.
func TestKeyNamesAndDamagedFiles(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "keys")
	keys := OpenKeys(dir)
	for _, bad := range []string{"", "Laptop", "-laptop", "lap top", "lap/top", strings.Repeat("a", 33)} {
		if _, _, err := keys.Add(bad); err == nil {
			t.Errorf("a key named %q was made", bad)
		}
	}
	id, _, err := keys.Add("laptop")
	if err != nil {
		t.Fatal(err)
	}
	// A file that is not a key's, beside the keys, is passed by.
	if err := os.WriteFile(filepath.Join(dir, "notes.key"), []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err := keys.List(); err != nil || len(list) != 1 {
		t.Errorf("List with a file that is not a key = %v, %v", list, err)
	}
	// Taken once, so cached; then damaged: refused, not served from the cache.
	if _, ok := keys.Secret(id); !ok {
		t.Fatal("the key made")
	}
	path := filepath.Join(dir, id+".key")
	if err := os.WriteFile(path, []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys.Secret(id); ok {
		t.Error("a damaged key file was taken")
	}
	// Sealed for keys, but not a key's content.
	for _, content := range []string{"not json", `{"name":"Lap Top","secret":"x"}`, `{"name":"laptop","secret":""}`} {
		if err := identity.SaveSecret(path, keyPurpose, []byte(content)); err != nil {
			t.Fatal(err)
		}
		if _, ok := keys.Secret(id); ok {
			t.Errorf("a key file holding %s was taken", content)
		}
	}
	if _, err := keys.List(); err == nil || !strings.Contains(err.Error(), id) {
		t.Errorf("List with a damaged key = %v, want an error naming it", err)
	}
	// A secret kept for another purpose never opens as a key.
	if err := identity.SaveSecret(path, "bucket-secret", []byte(`{"name":"laptop","secret":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys.Secret(id); ok {
		t.Error("a secret kept for another purpose was taken for a key")
	}
}

// Keys made at once by two people are all kept.
func TestKeysMadeAtOnceAreAllKept(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "keys")
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Go(func() {
			id, _, err := OpenKeys(dir).Add("m" + string(rune('a'+i)))
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	list, err := OpenKeys(dir).List()
	if err != nil || len(list) != len(ids) {
		t.Fatalf("%d keys made, %d listed (%v)", len(ids), len(list), err)
	}
}
