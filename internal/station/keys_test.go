package station

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// A machine's groups on one bucket share an access key's secret: it is
// found kept for another group, this group's own first, then the others in
// their order; never for another key id, endpoint or region, and the same
// endpoint with a last slash, or the region left as "auto", is the same key
// (design 31, C2).
func TestAKeptSecretIsFoundForTheSameKey(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	_, c := fakeBucket(t)
	if secret, group, _ := s.Workspace().KeptSecret(ctx, prefixed(c, "w1/")); secret != "" || group != "" {
		t.Errorf("a secret found with no group set up: %q", group)
	}
	if _, err := s.Init(ctx, Bucket(prefixed(c, "g1/"), s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	w := prefixed(c, "w1/")
	if secret, group, refused := s.Workspace().KeptSecret(ctx, w); secret != s3fake.Secret || group != "memory" || len(refused) != 0 {
		t.Errorf("the workspace found the secret kept for %q (%v), refused %v", group, secret == s3fake.Secret, refused)
	}
	for name, other := range map[string]func(*remote.S3Config){
		"key id":   func(c *remote.S3Config) { c.KeyID = "another" },
		"endpoint": func(c *remote.S3Config) { c.Endpoint += "/other" },
		"region":   func(c *remote.S3Config) { c.Region = "eu" },
	} {
		o := w
		other(&o)
		if secret, group, _ := s.Workspace().KeptSecret(ctx, o); secret != "" {
			t.Errorf("another %s found the secret kept for %q", name, group)
		}
		if names := s.Workspace().SharingKey(o); len(names) != 0 {
			t.Errorf("another %s is shared with %v", name, names)
		}
	}
	for name, same := range map[string]func(*remote.S3Config){
		"a last slash": func(c *remote.S3Config) { c.Endpoint += "/" },
		"auto":         func(c *remote.S3Config) { c.Region = "auto" },
	} {
		o := w
		same(&o)
		if secret, group, _ := s.Workspace().KeptSecret(ctx, o); secret != s3fake.Secret || group != "memory" {
			t.Errorf("the same key with %s found the secret kept for %q", name, group)
		}
	}
	if names := s.Workspace().SharingKey(w); !slices.Equal(names, []string{"memory"}) {
		t.Errorf("the key is shared with %v", names)
	}
	root := workspaceRoot(t)
	if _, err := s.InitWorkspace(ctx, Bucket(w, s3fake.Secret), root); err != nil {
		t.Fatal(err)
	}
	conf := prefixed(c, "c1/")
	if _, group, _ := s.Workspace().KeptSecret(ctx, conf); group != "workspace" {
		t.Errorf("the workspace's own secret is not found first: %q", group)
	}
	if _, group, _ := s.Config().KeptSecret(ctx, conf); group != "memory" {
		t.Errorf("the config group did not find memory's first: %q", group)
	}
	if names := s.Config().SharingKey(conf); !slices.Equal(names, []string{"memory", "workspace"}) {
		t.Errorf("the key is shared with %v", names)
	}
	if names := s.Workspace().SharingKey(conf); !slices.Equal(names, []string{"memory"}) {
		t.Errorf("the workspace shares the key with %v, itself among them", names)
	}

	// A kept secret the bucket refuses is said and passed over, and so is
	// one that does not open: the next group's is found.
	if err := identity.SaveSecret(s.secretPath(), secretPurpose, []byte("not the secret")); err != nil {
		t.Fatal(err)
	}
	if secret, group, refused := s.Config().KeptSecret(ctx, conf); secret != s3fake.Secret || group != "workspace" || !slices.Equal(refused, []string{"memory"}) {
		t.Errorf("past memory's refused secret: %q (%v), refused %v", group, secret == s3fake.Secret, refused)
	}
	if err := os.Remove(s.secretPath()); err != nil {
		t.Fatal(err)
	}
	if secret, group, refused := s.Config().KeptSecret(ctx, conf); secret != s3fake.Secret || group != "workspace" || len(refused) != 0 {
		t.Errorf("past memory's secret that does not open: %q (%v), refused %v", group, secret == s3fake.Secret, refused)
	}
}

// A kept secret the bucket refuses (one rolled since), one that does not
// open, one of a group whose record does not read, and one of a group whose
// leave stopped midway are passed over.
func TestAKeptSecretThatCannotServeIsPassedOver(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	_, c := fakeBucket(t)
	if _, err := s.Init(ctx, Bucket(prefixed(c, "g1/"), s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	w := prefixed(c, "w1/")
	if err := identity.SaveSecret(s.secretPath(), secretPurpose, []byte("not the secret")); err != nil {
		t.Fatal(err)
	}
	if secret, group, refused := s.Workspace().KeptSecret(ctx, w); secret != "" || !slices.Equal(refused, []string{"memory"}) {
		t.Errorf("a secret the bucket refuses was found, kept for %q; refused %v", group, refused)
	}
	if err := os.Remove(s.secretPath()); err != nil {
		t.Fatal(err)
	}
	if secret, group, refused := s.Workspace().KeptSecret(ctx, w); secret != "" || len(refused) != 0 {
		t.Errorf("a secret that does not open was found, kept for %q; refused %v", group, refused)
	}
	if err := identity.SaveSecret(s.secretPath(), secretPurpose, []byte(s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	if secret, _, _ := s.Workspace().KeptSecret(ctx, w); secret != s3fake.Secret {
		t.Fatal("the good secret is not found")
	}
	record, err := os.ReadFile(s.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.configPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if secret, group, _ := s.Workspace().KeptSecret(ctx, w); secret != "" {
		t.Errorf("the secret of a group whose record does not read was found, kept for %q", group)
	}
	if err := os.WriteFile(s.configPath(), record, 0o600); err != nil {
		t.Fatal(err)
	}
	mark, err := json.Marshal(leaving{Dir: s.leftDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.leavingPath(), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	if secret, group, _ := s.Workspace().KeptSecret(ctx, w); secret != "" {
		t.Errorf("the secret of a group leaving was found, kept for %q", group)
	}
	if names := s.Workspace().SharingKey(w); len(names) != 0 {
		t.Errorf("a group leaving shares the key: %v", names)
	}
}

// A bucket that does not answer in time does not hold the command: the kept
// secret is used all the same, and what follows says whether the bucket can
// be reached (found by the independent review of C2). Not parallel: it sets
// how long a try may take.
func TestAKeptSecretIsTriedForALimitedTime(t *testing.T) {
	try := keptSecretTry
	keptSecretTry = 100 * time.Millisecond
	t.Cleanup(func() { keptSecretTry = try })
	s := machineAt(t)
	f, c := fakeBucket(t)
	if _, err := s.Init(ctx, Bucket(prefixed(c, "g1/"), s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	f.Fault = func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		<-r.Context().Done()
		return true
	}
	start := time.Now()
	secret, group, refused := s.Workspace().KeptSecret(ctx, prefixed(c, "w1/"))
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("a bucket that does not answer held the try %v", took)
	}
	if secret != s3fake.Secret || group != "memory" || len(refused) != 0 {
		t.Errorf("past a bucket that does not answer: %q (%v), refused %v", group, secret == s3fake.Secret, refused)
	}
}
