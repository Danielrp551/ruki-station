package reconcile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// A remote that does not answer one object leaves that object for a later
// cycle, and the cycle goes on with the others (design, step 13, 13b, and
// its revision R6 to R8). R2 listed 12 incidents in two weeks, from 15
// minutes to more than six hours; no try within a cycle rides them out, and
// one object left unanswered ended the whole cycle. Records, logs and
// markers are not objects left for later: they are the cycle's commit
// points, and their failure still ends it.

// errUntried reports a blob request the cycle's hard deadline cut: never
// tried for good, the next cycle tries it.
var errUntried = errors.New("reconcile: not tried before the cycle's end")

// unansweredRun is how many objects in a row the remote may leave
// unanswered, not counting answers to slow down, before a cycle stops: past
// it the remote is down, not one object.
const unansweredRun = 8

// hardAfter is how long past its deadline a cycle's blob requests may run:
// the deadline stops a cycle starting work (8 minutes), a request under way
// may wait a minute for each of its tries, and the scheduled task stops a
// run at 10 minutes (a cycle that retried ran 602 s).
const hardAfter = time.Minute

// unanswered tells whether err leaves one object for a later cycle: the
// remote did not serve it now, or the cycle's end cut it.
func unanswered(err error) bool {
	return errors.Is(err, remote.ErrUnavailable) || errors.Is(err, errUntried)
}

// hardContext returns ctx bounded by the cycle's hard deadline, for its
// blob requests, and its cancel. A cycle with no deadline (a preview) has
// none.
func (c *wrun) hardContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.p.Deadline <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, c.start.Add(c.p.Deadline+cmp.Or(c.p.hardAfter, hardAfter)))
}

// asUntried says err as errUntried when it is the failure of a request ctx,
// a hard context, cut at its deadline.
func asUntried(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, errUntried) {
		return fmt.Errorf("%w: %w", errUntried, err)
	}
	return err
}

// answered keeps what the remote did with one object's request: an answer
// ends a run of unanswered ones; one unanswered adds to it, but for an
// answer to slow down (the gets are halved for those: wfetch.go), and the
// run reaching unansweredRun stops the cycle as cut.
func (c *wrun) answered(err error) {
	switch {
	case err == nil:
		c.unansweredInRow.Store(0)
	case errors.Is(err, remote.ErrUnavailable) && !remote.SlowedDown(err):
		c.unansweredAll.Add(1)
		if c.unansweredInRow.Add(1) >= unansweredRun && c.gaveOut.CompareAndSwap(false, true) {
			c.gaveOutBy.Store(err.Error())
		}
	case unanswered(err):
		c.unansweredAll.Add(1)
	}
}

// sayUnanswered says, among the notes of the cycle as a whole, what the
// remote left unanswered this cycle.
func (c *wrun) sayUnanswered() {
	n := c.unansweredAll.Load()
	if n == 0 {
		return
	}
	objects := "objects"
	if n == 1 {
		objects = "object"
	}
	note := fmt.Sprintf("%d %s not taken or given now, the remote not answering or the cycle's end coming first: their files wait for the next cycle", n, objects)
	if c.gaveOut.Load() {
		by, _ := c.gaveOutBy.Load().(string)
		note = fmt.Sprintf("the remote left %d objects in a row unanswered, %d in all (the last: %s): the cycle stopped there, the next goes on", unansweredRun, n, by)
	}
	c.r.CycleNotes = append(c.r.CycleNotes, note)
}
