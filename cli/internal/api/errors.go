package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// neo answers every failed REST call with grpc-gateway's error body, a google.rpc.Status in protojson:
//
//	{"code": 7, "message": "API keys can't do this. Use the app.", "details": [
//	  {"@type": "type.googleapis.com/neo.v1.Refusal", "reason": "api_key_not_allowed", "message": "...",
//	   "actionLabel": "", "actionPath": "", "params": {}}]}
//
// code is the gRPC status code (google.rpc.Code), the HTTP status follows it (403 for 7) except for refusals whose
// reason has its own (409, 410, 412). The details neo attaches are neo.v1.Refusal (a denial the caller may act on),
// neo.v1.QuotaExceeded (scan and build rate limits) and google.rpc.ErrorInfo. Rate limits also send Retry-After, and
// every answer carries X-Request-Id.

// Detail type names (the part of "@type" after the last slash).
const (
	typeRefusal       = "neo.v1.Refusal"
	typeQuotaExceeded = "neo.v1.QuotaExceeded"
	typeErrorInfo     = "google.rpc.ErrorInfo"
)

// Error is a call neo answered with a status outside 2xx, decoded from neo's error body when it has that shape.
type Error struct {
	// StatusCode is the HTTP status.
	StatusCode int
	// HasStatus is true when the body was neo's error shape; Code is then its gRPC status code.
	HasStatus bool
	Code      int
	// Message is neo's message (plain words, sentence case), or the HTTP status text when the body had none.
	Message string
	// Details are the raw status details; the known ones are also decoded below.
	Details []json.RawMessage
	Refusal *Refusal
	Quota   *QuotaExceeded
	Info    *ErrorInfo
	// ActionURL is the refusal's action path on the API host (the web app's page that resolves it).
	ActionURL string
	// RetryAfter is how long to wait before trying again (Retry-After, or the quota detail).
	RetryAfter time.Duration
	// RequestID is X-Request-Id, for support.
	RequestID string
	// Location is a redirect's target (neomcps does not follow redirects).
	Location string
	// CredentialSource names where the refused credential came from, on 401 (Token.Source).
	CredentialSource string
	// Body is the response body as received.
	Body []byte
}

// Refusal is neo.v1.Refusal: a denial the caller may act on, such as a missing permission or a plan limit. It
// travels only as an error detail, so spec/openapi.json has no definition of it; PlanRefusal is generated.
type Refusal struct {
	Reason      string            `json:"reason"`
	Message     string            `json:"message"`
	ActionLabel string            `json:"actionLabel"`
	ActionPath  string            `json:"actionPath"`
	Params      map[string]string `json:"params"`
	Plan        *PlanRefusal      `json:"plan"`
}

// QuotaExceeded is neo.v1.QuotaExceeded: a scan or build rate limit.
type QuotaExceeded struct {
	Kind              string `json:"kind"`
	Limit             Int64  `json:"limit"`
	WindowSeconds     Int64  `json:"windowSeconds"`
	RetryAt           string `json:"retryAt"`
	RetryAfterSeconds Int64  `json:"retryAfterSeconds"`
}

// ErrorInfo is google.rpc.ErrorInfo.
type ErrorInfo struct {
	Reason   string            `json:"reason"`
	Domain   string            `json:"domain"`
	Metadata map[string]string `json:"metadata"`
}

// Int64 decodes a protojson int64, which arrives as a JSON string ("720"); a plain number is accepted too.
type Int64 int64

// UnmarshalJSON implements json.Unmarshaler.
func (n *Int64) UnmarshalJSON(b []byte) error {
	s := string(bytes.TrimSpace(b))
	if s == "null" {
		return nil
	}
	if unq, err := strconv.Unquote(s); err == nil {
		s = unq
	}
	if s == "" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("int64 value %s: %w", b, err)
	}
	*n = Int64(v)
	return nil
}

// Error formats e as "message (HTTP status, reason)".
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Message)
	b.WriteString(" (HTTP ")
	b.WriteString(strconv.Itoa(e.StatusCode))
	if r := e.Reason(); r != "" {
		b.WriteString(", ")
		b.WriteString(r)
	}
	b.WriteString(")")
	return b.String()
}

// Reason is the most specific machine-readable reason: the refusal's, the ErrorInfo's, else the status code's name.
func (e *Error) Reason() string {
	switch {
	case e.Refusal != nil && e.Refusal.Reason != "":
		return e.Refusal.Reason
	case e.Info != nil && e.Info.Reason != "":
		return e.Info.Reason
	}
	return e.CodeName()
}

// CodeName is the gRPC status code's name in lower case (not_found, permission_denied), "" without neo's body.
func (e *Error) CodeName() string {
	if !e.HasStatus {
		return ""
	}
	if e.Code >= 0 && e.Code < len(codeNames) {
		return codeNames[e.Code]
	}
	return "code_" + strconv.Itoa(e.Code)
}

// codeNames are google.rpc.Code's names, by number.
var codeNames = [...]string{
	"ok", "cancelled", "unknown", "invalid_argument", "deadline_exceeded", "not_found", "already_exists",
	"permission_denied", "resource_exhausted", "failed_precondition", "aborted", "out_of_range", "unimplemented",
	"internal", "unavailable", "data_loss", "unauthenticated",
}

// decodeError builds the Error of a response outside 2xx. base is the API's base URL (for the action link).
func decodeError(resp *http.Response, body []byte, base *url.URL) *Error {
	e := &Error{
		StatusCode: resp.StatusCode,
		RequestID:  resp.Header.Get("X-Request-Id"),
		Location:   resp.Header.Get("Location"),
		Body:       body,
	}
	e.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())

	var st struct {
		Code    *int              `json:"code"`
		Message string            `json:"message"`
		Details []json.RawMessage `json:"details"`
	}
	if json.Unmarshal(body, &st) == nil && (st.Code != nil || st.Message != "") {
		e.HasStatus = st.Code != nil
		if st.Code != nil {
			e.Code = *st.Code
		}
		e.Message = st.Message
		e.Details = st.Details
	}
	for _, d := range e.Details {
		var head struct {
			Type string `json:"@type"`
		}
		if json.Unmarshal(d, &head) != nil {
			continue
		}
		switch head.Type[strings.LastIndexByte(head.Type, '/')+1:] {
		case typeRefusal:
			if r := new(Refusal); json.Unmarshal(d, r) == nil && e.Refusal == nil {
				e.Refusal = r
			}
		case typeQuotaExceeded:
			if q := new(QuotaExceeded); json.Unmarshal(d, q) == nil && e.Quota == nil {
				e.Quota = q
			}
		case typeErrorInfo:
			if i := new(ErrorInfo); json.Unmarshal(d, i) == nil && e.Info == nil {
				e.Info = i
			}
		}
	}
	if e.Message == "" && e.Refusal != nil {
		e.Message = e.Refusal.Message
	}
	if e.Message == "" {
		e.Message = statusText(resp.StatusCode)
	}
	if e.RetryAfter == 0 && e.Quota != nil && e.Quota.RetryAfterSeconds > 0 {
		e.RetryAfter = time.Duration(e.Quota.RetryAfterSeconds) * time.Second
	}
	if e.Refusal != nil {
		e.ActionURL = actionURL(base, e.Refusal.ActionPath)
	}
	return e
}

// statusText is the HTTP status text in sentence case ("Bad gateway").
func statusText(code int) string {
	t := http.StatusText(code)
	if t == "" {
		return "Unexpected HTTP status " + strconv.Itoa(code)
	}
	return t[:1] + strings.ToLower(t[1:])
}

// parseRetryAfter reads Retry-After as seconds or an HTTP date; 0 when absent or unreadable.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now).Round(time.Second)
	}
	return 0
}

// actionURL joins a refusal's SPA path (/o/acme/settings/billing?plan=pro) to the API host, which also serves the
// web app. Anything but a same-host path is ignored.
func actionURL(base *url.URL, path string) string {
	if base == nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	ref, err := url.Parse(path)
	if err != nil || ref.Scheme != "" || ref.Host != "" {
		return ""
	}
	root := &url.URL{Scheme: base.Scheme, Host: base.Host}
	return root.ResolveReference(ref).String()
}
