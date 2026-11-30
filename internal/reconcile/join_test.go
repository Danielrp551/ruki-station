package reconcile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// forgedEnrollment returns an enroll record for the PC that claims to be the
// laptop's, signed by the stranger, listing the stranger as a member and
// carrying an epoch key the stranger chose, wrapped for the PC.
func forgedEnrollment(t *testing.T, laptop, pc, stranger Machine, seq uint64, prev [32]byte) ([]byte, seal.EpochKey) {
	t.Helper()
	evil := seal.NewEpochKey()
	wrap, err := seal.Wrap(evil, pc.Identity.Age.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(enrollment{Member: keysOf(pc.Identity), Wrap: wrap, Members: map[string]memberKeys{
		laptop.Identity.Machine:   keysOf(laptop.Identity),
		pc.Identity.Machine:       keysOf(pc.Identity),
		stranger.Identity.Machine: keysOf(stranger.Identity),
	}})
	forged, err := ledger.Sign(ledger.Record{Machine: laptop.Identity.Machine, Seq: seq, Prev: prev, Epoch: 1, Kind: ledger.Enroll, Body: body}, stranger.Identity.Signing)
	if err != nil {
		t.Fatal(err)
	}
	return forged, evil
}

// Found by the independent review: a hostile remote stores a forged
// enrollment for the PC under another name, copying the laptop's public
// keys into it, so that its fingerprint is the laptop's. The PC must join by
// the real enrollment only: trusting no stranger, holding the real epoch key,
// and never writing the stranger's files.
func TestAForgedEnrollmentBesideTheRealOneIsNotBelieved(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc, stranger := machine(t, root), machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, pc); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc)); err != nil {
		t.Fatal(err)
	}
	forged, evil := forgedEnrollment(t, laptop, pc, stranger, 1, [32]byte{})
	// Sorted first, so it is the first enrollment a careless search finds.
	if err := stranger.Remote.Put(ctx, "logs/00000000000000000000000000000000/000000000001", forged); err != nil {
		t.Fatal(err)
	}
	if err := Join(ctx, pc, fingerprintOf(laptop)); err != nil {
		t.Fatalf("Join by the real enrollment = %v", err)
	}
	s := openSession(t, pc)
	_, trusted := s.state.Members[stranger.Identity.Machine]
	key := s.key
	s.close()
	if trusted {
		t.Error("the PC trusts the stranger, whom no member enrolled")
	}
	if key == evil {
		t.Fatal("the PC holds the epoch key the hostile remote chose")
	}
	ls := openSession(t, laptop)
	real := ls.key
	ls.close()
	if key != real {
		t.Error("the PC does not hold the laptop's epoch key")
	}

	// The stranger publishes a file sealed with its key in its own log.
	content := []byte("---\nname: x\n---\nwritten by a stranger\n")
	v := Version{Path: "C--src-x/memory/evil.md", Content: seal.Name(evil, content), Blob: ledger.BlobName(stranger.Identity.Machine, evil, content)}
	sealed, _ := ledger.SealBlob(evil, 1, v.Blob, content)
	_ = stranger.Remote.Put(ctx, v.Blob, sealed)
	cb, _ := json.Marshal(changeBody{Versions: []Version{v}})
	r := ledger.Record{Machine: stranger.Identity.Machine, Seq: 1, Epoch: 1, Kind: ledger.Change}
	r.Body = ledger.SealBody(evil, r, cb)
	appendSigned(t, stranger, r)
	st := station{pc, tree{t.TempDir()}}
	st.cycle(t)
	if _, ok := st.read(t, v.Path); ok {
		t.Error("the PC wrote the stranger's file")
	}
}

// A hostile remote that puts the forged enrollment in the real one's place
// leaves nothing to join by: the laptop's log no longer opens with its keys.
func TestAForgedEnrollmentInTheRealOnesPlaceIsRefused(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc, stranger := machine(t, root), machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, pc); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc)); err != nil {
		t.Fatal(err)
	}
	genesis, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 1))))
	forged, _ := forgedEnrollment(t, laptop, pc, stranger, 2, ledger.Digest(genesis))
	overwrite(t, root, ledger.Name(laptop.Identity.Machine, 2), forged)
	if err := Join(ctx, pc, fingerprintOf(laptop)); err == nil {
		t.Fatal("the PC joined by an enrollment the laptop did not sign")
	}
	if stateExists(pc.State) {
		t.Error("a refused join left a state")
	}
}

// Found by the independent review: an Enroll stopped after its record was
// published, run again, must not enroll the machine a second time.
func TestAnEnrollRunAgainEnrollsOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	fp, err := Request(ctx, pc)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(laptop.State, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fp); err != nil {
		t.Fatal(err)
	}
	// As if the first Enroll stopped after publishing, before saving.
	if err := os.WriteFile(filepath.Join(laptop.State, stateFile), before, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fp); err != nil {
		t.Fatal(err)
	}
	enrolls := 0
	for seq := uint64(1); ; seq++ {
		object, err := laptop.Remote.Get(ctx, ledger.Name(laptop.Identity.Machine, seq), ledger.MaxRecord)
		if err != nil {
			break
		}
		if r, _ := ledger.Peek(object); r.Kind == ledger.Enroll {
			enrolls++
		}
	}
	if enrolls != 1 {
		t.Errorf("the laptop's log holds %d enroll records for one machine", enrolls)
	}
}

// A request stored under a name the remote accepts but that is no machine id
// is refused, even with its fingerprint typed right: once enrolled, every
// other member would refuse to read the log that enrolled it.
func TestEnrollRefusesWhatIsNoMachineID(t *testing.T) {
	t.Parallel()
	laptop, _, root := pair(t)
	stranger := machine(t, root)
	keys := keysOf(stranger.Identity)
	keys.Machine = "abc"
	raw, _ := json.Marshal(keys)
	req, _ := json.Marshal(request{Keys: raw, Signature: seal.Sign(stranger.Identity.Signing, requestPurpose, raw)})
	if err := stranger.Remote.Put(ctx, requestName("abc"), req); err != nil {
		t.Fatal(err)
	}
	fp, err := keys.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, "abc", fp); err == nil {
		t.Error("a request under a name that is no machine id was enrolled")
	}
}

// Found by the independent review: two machines that each ran Init through
// a folder a file-sync tool copies, before either's genesis reached the
// other, kept two remotes in one folder, every cycle clean. Each cycle now
// says so.
func TestTwoRemotesMadeInOneFolderAreReported(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, b := machine(t, root), machine(t, root)
	h := &hiding{Remote: b.Remote}
	h.set(func(name string) bool { return strings.HasPrefix(name, "logs/"+a.Identity.Machine+"/") })
	bBehind := b
	bBehind.Remote = h
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := Init(ctx, bBehind); err != nil {
		t.Fatalf("the second Init, not seeing the first's genesis: %v", err)
	}
	h.set(nil)
	for _, m := range []Machine{a, b} {
		other := b.Identity.Machine
		if m.Identity.Machine == b.Identity.Machine {
			other = a.Identity.Machine
		}
		r, err := Cycle(ctx, m, tree{t.TempDir()}, policy())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, other) && strings.Contains(n, "two machines ran init") }) {
			t.Errorf("a cycle does not report the other remote in the folder: %v", r.Notes)
		}
	}
	// A plain pair reports nothing of the kind.
	laptop, _, _ := pair(t)
	r, err := Cycle(ctx, laptop, tree{t.TempDir()}, policy())
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "ran init") }) {
		t.Errorf("a remote with one genesis reports another: %v", r.Notes)
	}
}
