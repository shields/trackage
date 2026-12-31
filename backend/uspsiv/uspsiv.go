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

// Package uspsiv implements the trackage Tracker interface against USPS
// Informed Visibility Mail Tracking & Reporting (IV-MTR).
//
// IV-MTR tracks letters and flats by Intelligent Mail barcode (IMb). It
// authenticates with a USPS Business Customer Gateway username and
// password, and returns scans only for mail whose Mailer ID the account
// owns or has been delegated, for 30 days after each scan. It does not
// return Business Reply Mail through this lookup.
//
// IV-MTR gives scan times without a UTC offset. They are in the time zone of
// the facility, which this package finds from its ZIP Code.
//
// API reference: the IV-MTR API Developer Toolkit, linked from
// https://postalpro.usps.com/informedvisibility/APItoolkit
package uspsiv

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"msrl.dev/trackage"
)

const (
	backendName    = "usps_iv"
	defaultBaseURL = "https://iv.usps.com"
	defaultAuthURL = "https://services.usps.com"

	loginPath  = "/oauth/authenticate"
	lookupPath = "/ivws_api/informedvisapi/api/mt/get/piece/imb/"

	// clientID and scope are constants that the toolkit publishes for every
	// IV-MTR API user.
	clientID = "687b8a36-db61-42f7-83f7-11c79bf7785e"
	scope    = "user.info.ereg,iv1.apis"

	// tokenMargin is how long before its stated expiry a token is replaced,
	// so that one does not expire on its way to the server.
	tokenMargin = time.Minute

	defaultHTTPTimeout = 30 * time.Second

	// codeDelivered is the "logical delivery event": USPS infers delivery
	// from the carrier's progress along the route.
	codeDelivered = "517"
)

// ErrInvalidIMb is returned when the tracking number is not an Intelligent
// Mail barcode: 20 digits, or 25, 29, or 31 with the routing ZIP Code.
var ErrInvalidIMb = errors.New("usps_iv: want an Intelligent Mail barcode of 20, 25, 29, or 31 digits, without spaces")

// ErrLogin is returned, with the cause, when USPS cannot be signed in to for any
// reason. The next Track sends the password again.
var ErrLogin = errors.New("usps_iv: login failed")

var reIMb = regexp.MustCompile(`^(?:[0-9]{20}|[0-9]{25}|[0-9]{29}|[0-9]{31})$`)

// unknownZone tags a scan time that has no UTC offset, from a facility whose
// time zone is unknown. The CLI prints times in a zone with this name as local,
// or without an offset in JSON.
var unknownZone = time.FixedZone("local", 0)

// Config configures a USPS Informed Visibility tracker.
type Config struct {
	// Username and Password are the Business Customer Gateway sign-in.
	// Required.
	Username string
	Password string

	// BaseURL overrides https://iv.usps.com, the lookup host.
	BaseURL string

	// AuthURL overrides https://services.usps.com, the login host.
	AuthURL string

	// HTTPClient overrides the default client, which has a 30-second timeout.
	HTTPClient *http.Client
}

// Tracker is the USPS Informed Visibility implementation of
// trackage.Tracker. It logs in on first use and keeps the access token, so
// reuse one Tracker for several lookups.
type Tracker struct {
	username string
	password string
	baseURL  string
	authURL  string
	client   *http.Client

	// lock guards accessToken and renewAt, and is held during login. It is a
	// channel so that a caller waiting for it can stop when its context ends.
	lock        chan struct{}
	accessToken string
	renewAt     time.Time
}

// New constructs a USPS Informed Visibility Tracker.
func New(c Config) *Tracker {
	t := &Tracker{
		username: c.Username,
		password: c.Password,
		baseURL:  strings.TrimRight(c.BaseURL, "/"),
		authURL:  strings.TrimRight(c.AuthURL, "/"),
		client:   c.HTTPClient,
		lock:     make(chan struct{}, 1),
	}
	if t.baseURL == "" {
		t.baseURL = defaultBaseURL
	}
	if t.authURL == "" {
		t.authURL = defaultAuthURL
	}
	if t.client == nil {
		t.client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return t
}

// Name returns "usps_iv".
func (*Tracker) Name() string { return backendName }

// Track fetches the scans of the mailpiece whose Intelligent Mail barcode is
// number. Carrier must be empty or trackage.CarrierUSPS.
//
// A piece that USPS has no data for returns trackage.StatusUnknown and no
// error, and one with data but no scans returns trackage.StatusPending.
// trackage.StatusDelivered means that USPS inferred delivery from the carrier's
// route: nobody scanned the piece at the address.
//
// If USPS rejects the password or the token, Track returns trackage.ErrAuth and
// does not retry, but the next Track logs in again. Do not keep calling it after
// ErrLogin, since repeated failed logins could lock the account.
func (t *Tracker) Track(ctx context.Context, carrier, number string) (*trackage.Tracking, error) {
	if carrier != "" && carrier != trackage.CarrierUSPS {
		return nil, fmt.Errorf("usps_iv: %w (%s)", trackage.ErrUnsupportedCarrier, carrier)
	}
	if !reIMb.MatchString(number) {
		return nil, ErrInvalidIMb
	}

	token, err := t.token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.baseURL+lookupPath+number, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	status, body, err := t.do(req)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		t.dropToken(ctx, token)
	}

	var reply lookupReply
	var parseErr error
	if len(bytes.TrimSpace(body)) > 0 {
		parseErr = json.Unmarshal(body, &reply)
	}
	if !isSuccess(status) {
		return nil, newAPIError(status, reply.Message)
	}
	if parseErr != nil {
		return nil, fmt.Errorf("usps_iv: parse response: %w", parseErr)
	}
	if reply.Data == nil && !isNoData(reply.Message) {
		apiErr := newAPIError(status, reply.Message)
		if strings.Contains(strings.ToLower(reply.Message), "not authorized") {
			apiErr.Cause = trackage.ErrAuth
		}
		return nil, apiErr
	}
	return normalize(number, &reply, body), nil
}

// isNoData reports whether the message of a reply without data means that
// USPS has nothing on the barcode, rather than that the lookup failed.
func isNoData(message string) bool {
	m := strings.ToLower(message)
	return m == "" || strings.Contains(m, "not found") || strings.Contains(m, "no results")
}

func (t *Tracker) token(ctx context.Context) (string, error) {
	select {
	case t.lock <- struct{}{}:
		defer func() { <-t.lock }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if time.Now().Before(t.renewAt) {
		return t.accessToken, nil
	}
	reply, err := t.login(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrLogin, err)
	}
	t.accessToken = reply.AccessToken
	// Round(0) drops the monotonic clock reading, which can stand still while
	// the machine sleeps.
	t.renewAt = time.Now().Round(0).Add(time.Duration(reply.ExpiresIn)*time.Second - tokenMargin)
	return t.accessToken, nil
}

// dropToken makes the next Track log in again, unless another goroutine has
// already replaced the rejected token or is replacing it when ctx ends.
func (t *Tracker) dropToken(ctx context.Context, rejected string) {
	select {
	case t.lock <- struct{}{}:
		defer func() { <-t.lock }()
	case <-ctx.Done():
		return
	}
	if t.accessToken == rejected {
		t.renewAt = time.Time{}
	}
}

type loginRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	GrantType    string `json:"grant_type"`
	ResponseType string `json:"response_type"`
	Scope        string `json:"scope"`
	ClientID     string `json:"client_id"`
}

type loginReply struct {
	AccessToken      string `json:"access_token"`
	ExpiresIn        int    `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (t *Tracker) login(ctx context.Context) (*loginReply, error) {
	if t.username == "" || t.password == "" {
		return nil, &trackage.APIError{
			Backend: backendName, Message: "both a username and a password are required", Cause: trackage.ErrAuth,
		}
	}
	enc, err := json.Marshal(loginRequest{
		Username:     t.username,
		Password:     t.password,
		GrantType:    "authorization",
		ResponseType: "token",
		Scope:        scope,
		ClientID:     clientID,
	})
	if err != nil {
		return nil, fmt.Errorf("usps_iv: marshal login body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.authURL+loginPath, bytes.NewReader(enc))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	status, body, err := t.do(req)
	if err != nil {
		return nil, err
	}

	var reply loginReply
	parseErr := json.Unmarshal(body, &reply)
	if isSuccess(status) && parseErr != nil {
		// parseErr can quote the reply, which may hold a token.
		return nil, newAPIError(status, "cannot parse the login reply")
	}
	if isSuccess(status) && reply.AccessToken != "" {
		return &reply, nil
	}
	apiErr := newAPIError(status, reply.ErrorDescription)
	apiErr.Code = reply.Error
	if isSuccess(status) || status == http.StatusBadRequest {
		apiErr.Cause = trackage.ErrAuth
	}
	return nil, apiErr
}

func (t *Tracker) do(req *http.Request) (status int, body []byte, err error) {
	req.Header.Set("Accept", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // close errors on tracker reads are inactionable
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

func isSuccess(status int) bool { return status >= 200 && status < 300 }

// newAPIError sets the sentinel that the HTTP status implies. A 404 gets
// none: the toolkit defines it as "Server could not be reached", not as an
// unknown barcode.
func newAPIError(status int, message string) *trackage.APIError {
	apiErr := &trackage.APIError{Backend: backendName, StatusCode: status, Message: message}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		apiErr.Cause = trackage.ErrAuth
	case http.StatusTooManyRequests:
		apiErr.Cause = trackage.ErrRateLimited
	default:
		// Other codes surface without a sentinel.
	}
	return apiErr
}

type lookupReply struct {
	Data    *piece `json:"data"`
	Message string `json:"message"`
}

type piece struct {
	AnticipatedDelivery string `json:"anticipated_delivery_date"`
	ExpectedDelivery    string `json:"expected_delivery_date"`
	Scans               []scan `json:"scans"`
}

type scan struct {
	Time          string         `json:"scan_date_time"`
	EventCode     jsontext.Value `json:"scan_event_code"` // a string, number, or null
	MailPhase     string         `json:"mail_phase"`
	FacilityCity  string         `json:"scan_facility_city"`
	FacilityState string         `json:"scan_facility_state"`
	FacilityZIP   string         `json:"scan_facility_zip"`
}

func (s *scan) code() string {
	if s.EventCode.Kind() == jsontext.KindNull {
		return ""
	}
	return strings.Trim(string(s.EventCode), `"`)
}

func (s *scan) location() string {
	parts := []string{s.FacilityCity, s.FacilityState, s.FacilityZIP}
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), ", ")
}

func normalize(number string, reply *lookupReply, raw []byte) *trackage.Tracking {
	out := &trackage.Tracking{
		Carrier:        trackage.CarrierUSPS,
		TrackingNumber: number,
		Status:         trackage.StatusUnknown,
		Description:    reply.Message,
		Raw:            jsontext.Value(bytes.TrimSpace(raw)),
	}
	if reply.Data == nil {
		return out
	}

	for _, s := range reply.Data.Scans {
		out.Events = append(out.Events, trackage.Event{
			Time:        parseTime(s.Time, zoneOf(s.FacilityZIP)),
			Status:      mapCode(s.code()),
			Substatus:   s.code(),
			Description: s.MailPhase,
			Location:    s.location(),
		})
	}
	sortEvents(out.Events)
	hasStatus := func(status trackage.Status) bool {
		return slices.ContainsFunc(out.Events, func(e trackage.Event) bool { return e.Status == status })
	}
	switch {
	case hasStatus(trackage.StatusException):
		out.Status = trackage.StatusException
	case hasStatus(trackage.StatusDelivered):
		out.Status = trackage.StatusDelivered
	case len(out.Events) > 0:
		out.Status = trackage.StatusInTransit
	default:
		out.Status = trackage.StatusPending
	}
	if len(out.Events) > 0 {
		latest := out.Events[len(out.Events)-1]
		out.Substatus = latest.Substatus
		out.Description = latest.Description
		out.LastUpdate = latest.Time
	}

	for _, date := range []string{reply.Data.AnticipatedDelivery, reply.Data.ExpectedDelivery} {
		if eta := parseTime(date, unknownZone); !eta.IsZero() {
			out.EstDelivery = &eta
			break
		}
	}
	return out
}

// sortEvents puts events in chronological order. An event in unknownZone is not
// at a known instant, so if there is one, all are ordered by wall clock.
func sortEvents(events []trackage.Event) {
	compare := time.Time.Compare
	if slices.ContainsFunc(events, func(e trackage.Event) bool { return e.Time.Location() == unknownZone }) {
		const wallClock = "2006-01-02T15:04:05.000000000"
		compare = func(a, b time.Time) int {
			return strings.Compare(a.Format(wallClock), b.Format(wallClock))
		}
	}
	slices.SortStableFunc(events, func(a, b trackage.Event) int { return compare(a.Time, b.Time) })
}

// mapCode translates an operation code, with or without its leading zeros,
// into the canonical enum. The exceptions are the active codes that the IV-MTR
// Operation Codes List uses only for return-to-sender processing; its
// forwarding and customs hold codes count as in transit.
func mapCode(code string) trackage.Status {
	switch strings.TrimLeft(code, "0") {
	case codeDelivered:
		return trackage.StatusDelivered
	case "59", "86", "91", "96", "99", "501", "506", "509", "801", "806", "809":
		return trackage.StatusException
	default:
		return trackage.StatusInTransit
	}
}

// parseTime accepts a scan time with or without a UTC offset, and a bare
// date, which becomes midnight UTC. A scan time without an offset is taken to
// be in zone. It returns the zero time for anything else.
func parseTime(s string, zone *time.Location) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, zone); err == nil {
		return t
	}
	return time.Time{}
}

var _ trackage.Tracker = (*Tracker)(nil)
