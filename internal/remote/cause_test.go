package remote

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
)

// What a cycle failed for is told by its error's type, wherever it is in it.
func TestCause(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"none":            {nil, ""},
		"the clock":       {&answer{status: http.StatusForbidden, code: "RequestTimeTooSkewed"}, ClockOff},
		"the secret":      {&answer{status: http.StatusForbidden, code: "SignatureDoesNotMatch"}, BadKey},
		"the key":         {&answer{status: http.StatusUnauthorized}, BadKey},
		"the disk":        {diskFullErrnos[0], NoDisk},
		"not answered":    {ErrUnavailable, NoRemote},
		"no network":      {&net.DNSError{Err: "no such host", Name: "r2"}, NoRemote},
		"another answer":  {&answer{status: http.StatusBadRequest, code: "InvalidArgument"}, ""},
		"another refusal": {&answer{status: http.StatusForbidden}, ""},
		"anything else":   {errors.New("the clock, the key and the disk"), ""},
	} {
		if got := Cause(tc.err); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		if tc.err != nil {
			if got := Cause(fmt.Errorf("station: %w", errors.Join(errors.New("x"), tc.err))); got != tc.want {
				t.Errorf("%s, wrapped: %q, want %q", name, got, tc.want)
			}
		}
	}
}
