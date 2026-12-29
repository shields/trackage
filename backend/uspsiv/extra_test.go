// Copyright © 2026 Michael Shields
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package uspsiv

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"msrl.dev/trackage"
)

func TestName(t *testing.T) {
	t.Parallel()
	if got := (&Tracker{}).Name(); got != "usps_iv" {
		t.Errorf("Name = %q", got)
	}
}

func TestParseTime(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"2026-01-02T15:04:05", "2026-01-02T15:04:05 local"},
		{"2026-01-02T15:04:05.678", "2026-01-02T15:04:05 local"},
		{"2026-01-02T15:04:05Z", "2026-01-02T15:04:05 UTC"},
		{"2026-01-02T15:04:05+00:00", "2026-01-02T15:04:05 +0000"},
		{"2026-01-02T15:04:05-13:30", "2026-01-02T15:04:05 -1330"},
		{"2026-01-02T15:04:05-0500", "2026-01-02T15:04:05 -0500"},
		{"2026-01-02", "2026-01-02T00:00:00 UTC"},
	}
	for _, c := range cases {
		got := parseTime(c.in, unknownZone)
		if s := got.Format("2006-01-02T15:04:05 MST"); s != c.want && got.Format("2006-01-02T15:04:05 -0700") != c.want {
			t.Errorf("parseTime(%q) = %q, want %q", c.in, s, c.want)
		}
		if isLocal := got.Location() == unknownZone; isLocal != strings.HasSuffix(c.want, "local") {
			t.Errorf("parseTime(%q) has location %q", c.in, got.Location())
		}
	}
	for _, in := range []string{"", "garbage"} {
		if got := parseTime(in, unknownZone); !got.IsZero() {
			t.Errorf("parseTime(%q) = %v, want zero", in, got)
		}
	}
}

func TestZoneOf(t *testing.T) {
	t.Parallel()
	for zip, want := range map[string]string{
		"00501":      "America/New_York",
		"00802":      "America/Puerto_Rico",
		"11256":      "America/New_York",
		"32401":      "America/Chicago",
		"37421":      "America/New_York",
		"57701":      "America/Denver",
		"60607":      "America/Chicago",
		"79910":      "America/Denver",
		"85026":      "America/Phoenix",
		"86515":      "America/Denver",
		"89199":      "America/Los_Angeles",
		"94188":      "America/Los_Angeles",
		"94188-0001": "America/Los_Angeles",
		"96820":      "Pacific/Honolulu",
		"96910":      "Pacific/Guam",
		"99530":      "America/Anchorage",
		"99546":      "America/Adak",
		"09012":      "local",
		"34002":      "local",
		"96201":      "local",
		"":           "local",
		"501":        "local",
		"K1A0B1":     "local",
	} {
		if got := zoneOf(zip).String(); got != want {
			t.Errorf("zoneOf(%q) = %q, want %q", zip, got, want)
		}
	}
}

func TestMustLoadZonePanics(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("no panic for an unknown time zone")
		}
	}()
	mustLoadZone("America/Nowhere")
}

func TestEventOrder(t *testing.T) {
	t.Parallel()
	const eastern, pacific = `{"scan_event_code":"1","scan_facility_zip":"11256","scan_date_time":"2026-01-02T10:00:00"}`,
		`{"scan_event_code":"2","scan_facility_zip":"94188","scan_date_time":"2026-01-02T09:00:00"}`
	const noZIP = `{"scan_event_code":"3","scan_date_time":"2026-01-02T09:30:00"}`
	for _, c := range []struct{ name, scans, want string }{
		{"by instant across zones", pacific + "," + eastern, "12"},
		{"by wall clock if a zone is unknown", eastern + "," + noZIP + "," + pacific, "231"},
	} {
		got, err := lookupReturning(http.StatusOK, `{"data":{"scans":[`+c.scans+`]}}`).tracker().
			Track(context.Background(), "", testIMb)
		if err != nil {
			t.Fatalf("Track: %v", err)
		}
		var order strings.Builder
		for _, e := range got.Events {
			order.WriteString(e.Substatus)
		}
		if order.String() != c.want {
			t.Errorf("%s: order = %s, want %s", c.name, order.String(), c.want)
		}
	}
}

func TestEstDeliveryPrefersAnticipated(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ anticipated, want string }{
		{`"2026-01-04"`, "2026-01-04"},
		{`null`, "2026-01-05"},
	} {
		f := lookupReturning(http.StatusOK,
			`{"data":{"anticipated_delivery_date":`+c.anticipated+`,"expected_delivery_date":"2026-01-05"}}`)
		got, err := f.tracker().Track(context.Background(), "", testIMb)
		if err != nil {
			t.Fatalf("Track: %v", err)
		}
		if got.EstDelivery == nil || got.EstDelivery.Format(time.DateOnly) != c.want {
			t.Errorf("anticipated %s: EstDelivery = %v, want %s", c.anticipated, got.EstDelivery, c.want)
		}
	}
}

func TestLocationSkipsMissingParts(t *testing.T) {
	t.Parallel()
	if got := (&scan{FacilityZIP: "90052"}).location(); got != "90052" {
		t.Errorf("location = %q", got)
	}
}

func TestMissingCredentials(t *testing.T) {
	t.Parallel()
	for _, c := range []Config{{Password: "p"}, {Username: "u"}} {
		f := lookupReturning(http.StatusOK, pieceJSON)
		c.HTTPClient = &http.Client{Transport: f}
		if _, err := New(c).Track(context.Background(), "", testIMb); !errors.Is(err, trackage.ErrAuth) {
			t.Errorf("got %v, want ErrAuth", err)
		}
		if f.logins != 0 {
			t.Error("a login was sent without full credentials")
		}
	}
}

func TestMalformedLookupReply(t *testing.T) {
	t.Parallel()
	_, err := lookupReturning(http.StatusOK, "not json").tracker().Track(context.Background(), "", testIMb)
	if err == nil || !strings.Contains(err.Error(), "parse response") {
		t.Errorf("got %v, want a parse error", err)
	}
}

func TestInvalidUTF8PasswordIsNotQuoted(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: lookupReturning(http.StatusOK, pieceJSON)}
	tr := New(Config{Username: "user", Password: "s3cret\xff", HTTPClient: client})
	_, err := tr.Track(context.Background(), "", testIMb)
	if err == nil || !strings.Contains(err.Error(), "marshal login body") {
		t.Fatalf("got %v, want a marshal error", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestBadURLs(t *testing.T) {
	t.Parallel()
	const bad = "http://example.com\x7f"
	client := &http.Client{Transport: lookupReturning(http.StatusOK, pieceJSON)}
	for _, c := range []Config{{AuthURL: bad}, {BaseURL: bad}} {
		c.Username, c.Password, c.HTTPClient = "user", "hunter2", client
		if _, err := New(c).Track(context.Background(), "", testIMb); err == nil {
			t.Errorf("AuthURL %q, BaseURL %q: want an error", c.AuthURL, c.BaseURL)
		}
	}
}

type errReadCloser struct{}

func (errReadCloser) Read([]byte) (int, error) { return 0, errors.New("read boom") }
func (errReadCloser) Close() error             { return nil }

type failingTransport struct {
	path     string
	bodyOnly bool
}

func (f failingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch {
	case !strings.HasPrefix(r.URL.Path, f.path):
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(loginOK))}, nil
	case f.bodyOnly:
		return &http.Response{StatusCode: http.StatusOK, Body: errReadCloser{}}, nil
	default:
		return nil, errors.New("dial boom")
	}
}

func TestTransportErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		transport failingTransport
		want      string
	}{
		{failingTransport{loginPath, false}, "dial boom"},
		{failingTransport{loginPath, true}, "read boom"},
		{failingTransport{lookupPath, false}, "dial boom"},
		{failingTransport{lookupPath, true}, "read boom"},
	} {
		tr := New(Config{Username: "user", Password: "hunter2", HTTPClient: &http.Client{Transport: c.transport}})
		_, err := tr.Track(context.Background(), "", testIMb)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want %q", c.transport, err, c.want)
		}
	}
}

type hangingTransport struct{ requests int }

func (h *hangingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h.requests++
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestContextEndsTheWaitForAnotherLogin(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		hanging := &hangingTransport{}
		tr := New(Config{Username: "user", Password: "hunter2", HTTPClient: &http.Client{Transport: hanging}})
		go func() { _, _ = tr.Track(t.Context(), "", testIMb) }()
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := tr.Track(ctx, "", testIMb); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v, want DeadlineExceeded", err)
		}
		tr.dropToken(ctx, "")
		if hanging.requests != 1 {
			t.Errorf("%d logins, want 1", hanging.requests)
		}
	})
}

func TestRenewAtHasNoMonotonicReading(t *testing.T) {
	t.Parallel()
	tr := lookupReturning(http.StatusOK, pieceJSON).tracker()
	if _, err := tr.Track(context.Background(), "", testIMb); err != nil {
		t.Fatalf("Track: %v", err)
	}
	if s := tr.renewAt.String(); strings.Contains(s, " m=") {
		t.Errorf("renewAt = %s", s)
	}
}
