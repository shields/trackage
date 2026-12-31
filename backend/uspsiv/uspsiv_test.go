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
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"msrl.dev/trackage"
)

const (
	testIMb = "0024310753219160736237660321839"

	loginOK = `{"token_type":"Bearer","access_token":"abcd==","expires_in":900,"refresh_token":"wxyz=="}`

	// pieceJSON is the sample response for Get Piece by IMb in the IV-MTR
	// API Developer Toolkit v2.6.4, section 4.1.1.1.
	pieceJSON = `{
  "message": null,
  "data": {
    "piece_id": "905d42f9-8920-11e8-8611-5553abcdfa9c",
    "mail_class": "First-Class Reply",
    "start_the_clock_facility_city": "SAN ANTONIO",
    "start_the_clock_facility_zip": "78284",
    "mail_shape": "Letter",
    "expected_delivery_date": "2018-06-04",
    "start_the_clock_facility_state": "TX",
    "edoc_submitter_crid": "20490640",
    "anticipated_delivery_date": "2018-06-04",
    "edoc_job_id": null,
    "parent_container_edoc_imcb": ["830812411106377277681234"],
    "scans": [
      {
        "scan_date_time": "2018-06-06T11:44:32",
        "scanner_type": "MPE",
        "scan_facility_zip": "90052",
        "mail_phase": "Phase 2 - Destination Processing",
        "device_id": "DBCS-057",
        "scan_facility_locale_key": "Z24121",
        "scan_event_code": "898",
        "handling_event_type": "A",
        "scan_facility_state": "CA",
        "scan_facility_name": "LOS ANGELES",
        "scan_facility_city": "LOS ANGELES"
      }
    ],
    "start_the_clock_facility_locale_key": "W26439",
    "parent_tray_edoc_imct": ["830812411106377277681234"],
    "start_the_clock_facility_name": "SAN ANTONIO",
    "start_the_clock_date": "2018-06-01",
    "imb": "0024310753219160736237660321839"
  }
}`
)

type reply struct {
	status int
	body   string
}

type fakeUSPS struct {
	login, lookup   reply
	logins, lookups int
}

func (f *fakeUSPS) RoundTrip(r *http.Request) (*http.Response, error) {
	var rep reply
	switch url := r.URL.String(); {
	case url == "https://services.usps.com/oauth/authenticate":
		f.logins++
		rep = f.login
	case strings.HasPrefix(url, "https://iv.usps.com/ivws_api/informedvisapi/api/mt/get/piece/imb/"):
		f.lookups++
		rep = f.lookup
	default:
		return nil, errors.New("unexpected request for " + url)
	}
	return &http.Response{StatusCode: rep.status, Body: io.NopCloser(strings.NewReader(rep.body))}, nil
}

func (f *fakeUSPS) tracker() *Tracker {
	return New(Config{Username: "user", Password: "hunter2", HTTPClient: &http.Client{Transport: f}})
}

func lookupReturning(status int, body string) *fakeUSPS {
	return &fakeUSPS{login: reply{http.StatusOK, loginOK}, lookup: reply{status, body}}
}

func TestTrackToolkitSample(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/authenticate", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("login Content-Type = %q", got)
		}
		var got map[string]string
		if err := json.UnmarshalRead(r.Body, &got); err != nil {
			t.Errorf("login body: %v", err)
		}
		want := map[string]string{
			"username":      "user",
			"password":      "p:w",
			"grant_type":    "authorization",
			"response_type": "token",
			"scope":         "user.info.ereg,iv1.apis",
			"client_id":     "687b8a36-db61-42f7-83f7-11c79bf7785e",
		}
		if len(got) != len(want) {
			t.Errorf("login body has %d fields, want %d", len(got), len(want))
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("login %s = %q, want %q", k, got[k], v)
			}
		}
		_, _ = w.Write([]byte(loginOK))
	})
	mux.HandleFunc("GET /ivws_api/informedvisapi/api/mt/get/piece/imb/"+testIMb,
		func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer abcd==" {
				t.Errorf("Authorization = %q", got)
			}
			_, _ = w.Write([]byte(pieceJSON))
		})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tr := New(Config{Username: "user", Password: "p:w", BaseURL: srv.URL + "/", AuthURL: srv.URL + "/"})
	got, err := tr.Track(context.Background(), trackage.CarrierUSPS, testIMb)
	if err != nil {
		t.Fatalf("Track: %v", err)
	}
	if got.Carrier != trackage.CarrierUSPS || got.TrackingNumber != testIMb {
		t.Errorf("identity = %q %q", got.Carrier, got.TrackingNumber)
	}
	if got.Status != trackage.StatusInTransit || got.Substatus != "898" ||
		got.Description != "Phase 2 - Destination Processing" {
		t.Errorf("status = %q %q %q", got.Status, got.Substatus, got.Description)
	}
	if s := got.LastUpdate.Format(time.RFC3339); s != "2018-06-06T11:44:32-07:00" {
		t.Errorf("LastUpdate = %s, want 11:44:32 in Los Angeles", s)
	}
	if got.EstDelivery == nil || got.EstDelivery.Format(time.DateOnly) != "2018-06-04" {
		t.Errorf("EstDelivery = %v", got.EstDelivery)
	}
	if string(got.Raw) != pieceJSON {
		t.Errorf("Raw = %s", got.Raw)
	}
	want := trackage.Event{
		Time: got.LastUpdate, Status: trackage.StatusInTransit, Substatus: "898",
		Description: "Phase 2 - Destination Processing", Location: "LOS ANGELES, CA, 90052",
	}
	if len(got.Events) != 1 || got.Events[0] != want {
		t.Errorf("Events = %+v, want [%+v]", got.Events, want)
	}
}

func TestStatusFromScans(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, scans   string
		want          trackage.Status
		wantSubstatus string
	}{
		{"no scans", `[]`, trackage.StatusPending, ""},
		{"null scans", `null`, trackage.StatusPending, ""},
		{"processing", `[{"scan_event_code":"898"}]`, trackage.StatusInTransit, "898"},
		{"forwarded", `[{"scan_event_code":"098"}]`, trackage.StatusInTransit, "098"},
		{"null code", `[{"scan_event_code":null}]`, trackage.StatusInTransit, ""},
		{"no code", `[{}]`, trackage.StatusInTransit, ""},
		{"delivered, newest first", `[
			{"scan_event_code":"517","scan_date_time":"2026-01-03T09:00:00"},
			{"scan_event_code":"898","scan_date_time":"2026-01-02T09:00:00"}]`, trackage.StatusDelivered, "517"},
		{"numeric code", `[{"scan_event_code":517}]`, trackage.StatusDelivered, "517"},
		{"processed after delivery", `[
			{"scan_event_code":"517","scan_date_time":"2026-01-02T09:00:00"},
			{"scan_event_code":"898","scan_date_time":"2026-01-03T09:00:00"}]`, trackage.StatusDelivered, "898"},
		{"return outranks delivery", `[
			{"scan_event_code":"091","scan_date_time":"2026-01-02T09:00:00"},
			{"scan_event_code":"517","scan_date_time":"2026-01-03T09:00:00"}]`, trackage.StatusException, "517"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := lookupReturning(http.StatusOK, `{"message":null,"data":{"scans":`+c.scans+`}}`)
			got, err := f.tracker().Track(context.Background(), "", testIMb)
			if err != nil {
				t.Fatalf("Track: %v", err)
			}
			if got.Status != c.want || got.Substatus != c.wantSubstatus {
				t.Errorf("status = %q %q, want %q %q", got.Status, got.Substatus, c.want, c.wantSubstatus)
			}
		})
	}
}

func TestMapCode(t *testing.T) {
	t.Parallel()
	for _, code := range []string{
		"059", "59", "086", "091", "096", "099", "501", "506", "509", "801", "806", "809",
	} {
		if got := mapCode(code); got != trackage.StatusException {
			t.Errorf("mapCode(%q) = %q, want exception", code, got)
		}
	}
	for _, code := range []string{
		"", "000", "052", "058", "093", "098", "103", "104", "503", "508", "516", "803", "808", "898",
	} {
		if got := mapCode(code); got != trackage.StatusInTransit {
			t.Errorf("mapCode(%q) = %q, want in_transit", code, got)
		}
	}
	if got := mapCode("517"); got != trackage.StatusDelivered {
		t.Errorf("mapCode(517) = %q, want delivered", got)
	}
}

func TestNoDataIsUnknown(t *testing.T) {
	t.Parallel()
	cases := []struct{ body, wantDescription string }{
		{"", ""},
		{" \n", ""},
		{`{"data":null,"message":null}`, ""},
		{`{"data":null,"message":"Barcode not found."}`, "Barcode not found."},
		{`{"data":null,"message":"No results found"}`, "No results found"},
	}
	for _, c := range cases {
		got, err := lookupReturning(http.StatusOK, c.body).tracker().Track(context.Background(), "", testIMb)
		if err != nil {
			t.Errorf("%q: %v", c.body, err)
			continue
		}
		if got.Status != trackage.StatusUnknown || got.Description != c.wantDescription ||
			got.Carrier != trackage.CarrierUSPS || got.TrackingNumber != testIMb {
			t.Errorf("%q: got %+v", c.body, got)
		}
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("%q: result does not marshal: %v", c.body, err)
		}
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()
	loginFails := func(status int, body string) *fakeUSPS { return &fakeUSPS{login: reply{status, body}} }
	cases := []struct {
		name        string
		usps        *fakeUSPS
		wantCause   error
		wantMessage string
	}{
		{
			"login 200 with error", loginFails(200, `{"error":"invalid_grant","error_description":"Bad sign-in"}`),
			trackage.ErrAuth, "usps_iv: invalid_grant: Bad sign-in",
		},
		{"login 200 without token", loginFails(200, `{}`), trackage.ErrAuth, "usps_iv: http 200"},
		{"login 200 not JSON", loginFails(200, `<html>`), nil, "usps_iv: cannot parse the login reply"},
		{"login 400", loginFails(400, `{"error":"invalid_grant"}`), trackage.ErrAuth, "usps_iv: invalid_grant"},
		{"login 401", loginFails(401, ``), trackage.ErrAuth, "usps_iv: http 401"},
		{"login 429", loginFails(429, ``), trackage.ErrRateLimited, "usps_iv: http 429"},
		{"login 503", loginFails(503, `<html>`), nil, "usps_iv: http 503"},
		{"lookup 401", lookupReturning(401, ``), trackage.ErrAuth, "usps_iv: http 401"},
		{
			"lookup 403", lookupReturning(403, `{"data":null,"message":"Unauthorized User"}`),
			trackage.ErrAuth, "usps_iv: Unauthorized User",
		},
		{"lookup 404", lookupReturning(404, `<html>`), nil, "usps_iv: http 404"},
		{
			"lookup 429", lookupReturning(429, `"Too many requests. Please try again later."`),
			trackage.ErrRateLimited, "usps_iv: http 429",
		},
		{
			"not authorized for the Mailer ID",
			lookupReturning(200, `{"data":null,"message":"User is not authorized to view data"}`),
			trackage.ErrAuth, "usps_iv: User is not authorized to view data",
		},
		{
			"other message", lookupReturning(200, `{"data":null,"message":"System unavailable"}`),
			nil, "usps_iv: System unavailable",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := c.usps.tracker().Track(context.Background(), "", testIMb)
			var apiErr *trackage.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("got %v, want an APIError", err)
			}
			if !errors.Is(apiErr.Cause, c.wantCause) {
				t.Errorf("Cause = %v, want %v", apiErr.Cause, c.wantCause)
			}
			if apiErr.Error() != c.wantMessage {
				t.Errorf("error = %q, want %q", apiErr, c.wantMessage)
			}
			if got, want := errors.Is(err, ErrLogin), c.usps.lookups == 0; got != want {
				t.Errorf("is ErrLogin = %t, want %t: %v", got, want, err)
			}
		})
	}
}

func TestRejectedBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		carrier, number string
		want            error
	}{
		{trackage.CarrierUPS, testIMb, trackage.ErrUnsupportedCarrier},
		{"", "9400111899223067387543", ErrInvalidIMb},
		{"", testIMb + "\n", ErrInvalidIMb},
		{"", "../" + testIMb[:17], ErrInvalidIMb},
		{"", "", ErrInvalidIMb},
	}
	for _, c := range cases {
		f := lookupReturning(http.StatusOK, pieceJSON)
		if _, err := f.tracker().Track(context.Background(), c.carrier, c.number); !errors.Is(err, c.want) {
			t.Errorf("Track(%q, %q) = %v, want %v", c.carrier, c.number, err, c.want)
		}
		if f.logins+f.lookups != 0 {
			t.Errorf("Track(%q, %q) sent a request", c.carrier, c.number)
		}
	}
}

func TestIMbLengths(t *testing.T) {
	t.Parallel()
	for _, n := range []int{20, 25, 29, 31} {
		tr := lookupReturning(http.StatusOK, pieceJSON).tracker()
		if _, err := tr.Track(context.Background(), "", testIMb[:n]); err != nil {
			t.Errorf("%d digits: %v", n, err)
		}
	}
}

func TestTokenIsReusedUntilShortlyBeforeExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := lookupReturning(http.StatusOK, pieceJSON)
		tr := f.tracker()
		for _, step := range []struct {
			wait       time.Duration
			wantLogins int
		}{
			{0, 1},
			{14*time.Minute - time.Second, 1},
			{time.Second, 2},
		} {
			time.Sleep(step.wait)
			if _, err := tr.Track(t.Context(), "", testIMb); err != nil {
				t.Fatalf("Track: %v", err)
			}
			if f.logins != step.wantLogins {
				t.Errorf("after %v: %d logins, want %d", step.wait, f.logins, step.wantLogins)
			}
		}
	})
}

func TestRejectedTokenIsDroppedWithoutRetry(t *testing.T) {
	t.Parallel()
	f := lookupReturning(http.StatusUnauthorized, "")
	tr := f.tracker()
	if _, err := tr.Track(context.Background(), "", testIMb); !errors.Is(err, trackage.ErrAuth) {
		t.Fatalf("got %v, want ErrAuth", err)
	}
	if f.logins != 1 || f.lookups != 1 {
		t.Errorf("%d logins and %d lookups, want 1 and 1", f.logins, f.lookups)
	}
	f.lookup = reply{http.StatusOK, pieceJSON}
	if _, err := tr.Track(context.Background(), "", testIMb); err != nil {
		t.Fatalf("Track after a rejected token: %v", err)
	}
	if f.logins != 2 {
		t.Errorf("%d logins, want 2", f.logins)
	}
}

func TestDropTokenKeepsANewerToken(t *testing.T) {
	t.Parallel()
	f := lookupReturning(http.StatusOK, pieceJSON)
	tr := f.tracker()
	if _, err := tr.Track(context.Background(), "", testIMb); err != nil {
		t.Fatalf("Track: %v", err)
	}
	tr.dropToken(context.Background(), "an older token")
	if _, err := tr.Track(context.Background(), "", testIMb); err != nil {
		t.Fatalf("Track: %v", err)
	}
	if f.logins != 1 {
		t.Errorf("%d logins, want 1", f.logins)
	}
}

func TestLoginErrorsHideCredentials(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"access_token":"s3cret","expires_in":"s3cret"}`,
		`{"access_token":"s3cret"`,
		`{"access_token":["s3cret"]}`,
		`{"access_token":"\ud800s3cret"}`,
	} {
		f := &fakeUSPS{login: reply{http.StatusOK, body}}
		_, err := f.tracker().Track(context.Background(), "", testIMb)
		if err == nil {
			t.Errorf("%s: want an error", body)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: error leaks a credential: %v", body, err)
		}
	}
}
