package station

import (
	"context"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// keptSecretTry is how long the bucket may take to say whether it takes a
// kept secret: past it the secret is used all the same, and what follows
// says whether the bucket can be reached at all (found by the independent
// review of C2: an address out of reach held the command a minute and a
// half before anything was said).
var keptSecretTry = 20 * time.Second

// KeptSecret returns the secret of the access key c names that this machine
// keeps for one of its groups, and that group's name, this group first: a
// group set up (not leaving) on a bucket of the same endpoint, region and
// key id, whose kept secret opens, and that c's bucket does not refuse. A
// machine is thus given each access key's secret once, whatever its groups
// (design 31, C2). Every group seals its secret for the same purpose, so a
// copy of it weakens nothing. A secret moved aside by a leave is never one.
// It returns "" when none is found, and in refused the groups whose kept
// secret the bucket refuses, as after the key's secret was rolled, for the
// person to be told.
func (s Station) KeptSecret(ctx context.Context, c remote.S3Config) (secret, group string, refused []string) {
	for _, g := range append([]Station{s}, s.others()...) {
		if !g.keepsKey(c) {
			continue
		}
		kept, err := identity.LoadSecret(g.secretPath(), secretPurpose)
		if err != nil {
			continue
		}
		r, err := remote.OpenS3(c, string(kept), nil)
		if err != nil {
			continue
		}
		try, cancel := context.WithTimeout(ctx, keptSecretTry)
		err = reconcile.CheckRemote(try, r, s.class())
		cancel()
		if remote.KeyRefused(err) {
			refused = append(refused, g.groupName())
			continue
		}
		return string(kept), g.groupName(), refused
	}
	return "", "", refused
}

// SharingKey names this machine's other groups that keep a secret for the
// access key c names, for a person who gives that key's secret again.
func (s Station) SharingKey(c remote.S3Config) []string {
	var names []string
	for _, g := range s.others() {
		if g.keepsKey(c) {
			names = append(names, g.groupName())
		}
	}
	return names
}

// keepsKey tells whether this group is set up, and not leaving, on a bucket
// reached with the access key c names: the same endpoint (a last slash
// aside), region ("auto" when none is named, as the client takes it) and
// key id.
func (s Station) keepsKey(c remote.S3Config) bool {
	rec, err := s.recorded()
	if err != nil || rec.S3 == nil {
		return false
	}
	return endpointOf(rec.S3.Endpoint) == endpointOf(c.Endpoint) && regionOf(rec.S3.Region) == regionOf(c.Region) && rec.S3.KeyID == c.KeyID
}

func endpointOf(e string) string { return strings.TrimSuffix(e, "/") }

func regionOf(r string) string {
	if r == "" {
		return "auto"
	}
	return r
}
