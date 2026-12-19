// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// maxTagScanBody caps the request body stripBodyTags will buffer.
const maxTagScanBody = 32 << 20

var (
	errBodyTooLarge = errors.New("request body exceeds the tag-scan limit")
	// errInvalidBody: a non-empty body that is not valid JSON (or a form that
	// does not parse). Fail closed: LiteLLM's Python parser is more lenient
	// than Go's (NaN, Infinity), so "Go cannot parse it" proves nothing.
	errInvalidBody = errors.New("request body is not valid")
	// errClientTags: a form body carrying a tags/metadata field.
	errClientTags = errors.New("client budget tags are not allowed in form bodies")
	// errClientParam: a body field LiteLLM honours per request that ACH refuses.
	errClientParam = errors.New("client-set LiteLLM control is not allowed")
)

// refusedParams are request fields LiteLLM honours per request, while ACH's
// Environment ceiling lives on the team, not the key. They are refused, not
// stripped: dropping one silently changes what the caller gets. The fallback
// fields are among them because LiteLLM checks a client fallback against the
// team's grants only while general_settings.enforce_fallback_model_access is
// on, the same switch that also blocks the admin's router fallbacks to models
// behind a granted alias.
var refusedParams = []string{
	"api_key", "deployment_id", "guardrails", "guardrail_config",
	"fallbacks", "context_window_fallbacks", "content_policy_fallbacks", "router_settings_override",
}

// refusedMetaParams are the same kind of field inside metadata objects.
var refusedMetaParams = []string{"guardrails", "guardrail_config"}

// tagBearing are the body keys LiteLLM reads budget tags from (as "tags", or
// inside the "metadata" / "litellm_metadata" objects); as form fields they
// are refused outright.
var tagBearing = []string{"tags", "metadata", "litellm_metadata"}

// stripBodyTags removes client-supplied budget tags from a request body.
// LiteLLM merges body "tags", "metadata.tags" and "litellm_metadata.tags"
// with ACH's x-litellm-tags header and charges every tag's budget, so a
// caller could otherwise bill "user:<someone else>" (review #5). Fail closed:
//   - every body except multipart/form-data and urlencoded forms is scanned as
//     JSON, whatever its Content-Type (LiteLLM parses them all as JSON); a
//     metadata value sent as a JSON string is parsed and re-encoded as an
//     object; a non-empty body that is not valid JSON is errInvalidBody;
//   - forms carrying a tags/metadata/litellm_metadata field are errClientTags;
//   - anything else is forwarded byte-identical (as are empty bodies).
//
// Never logs the body.
func stripBodyTags(r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxTagScanBody+1))
	if err != nil {
		return err
	}
	if len(raw) > maxTagScanBody {
		return errBodyTooLarge
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	// Starlette decodes headers as latin-1 and Python's strip() also removes
	// \xa0 and \x85, which Go's TrimSpace leaves in place: refuse any
	// non-ASCII or control byte (tab excepted) and repeated Content-Type
	// headers instead of guessing how LiteLLM would classify them.
	if cts := r.Header.Values("Content-Type"); len(cts) > 1 || (len(cts) == 1 && ambiguousHeader(cts[0])) {
		return errInvalidBody
	}
	// Classify exactly as LiteLLM does (http_parsing_utils.py): text before the
	// first ";", trimmed and lower-cased. mime.ParseMediaType is stricter
	// (duplicate params -> "") and would disagree on what is a form.
	ct := r.Header.Get("Content-Type")
	switch mediaType(ct) {
	case "multipart/form-data":
		return checkMultipart(raw, boundaryOf(ct))
	case "application/x-www-form-urlencoded":
		return checkURLEncoded(raw)
	}

	out, changed, err := stripJSONTags(raw)
	if err != nil || !changed {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(out))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(out)), nil }
	r.ContentLength = int64(len(out))
	r.Header.Set("Content-Length", strconv.Itoa(len(out)))
	r.Header.Del("Transfer-Encoding")
	r.TransferEncoding = nil
	return nil
}

func mediaType(ct string) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
}

// formFieldName drops a trailing "[]": it names the same field.
func formFieldName(name string) string { return strings.TrimSuffix(name, "[]") }

func isRefusedParam(name string) bool {
	for _, k := range refusedParams {
		if strings.EqualFold(formFieldName(name), k) {
			return true
		}
	}
	return false
}

func hasTagField(name string) bool {
	// A bracketed suffix names the same field.
	if strings.HasPrefix(strings.ToLower(name), "litellm_metadata[") {
		return true
	}
	for _, k := range tagBearing {
		if strings.EqualFold(formFieldName(name), k) {
			return true
		}
	}
	return false
}

func checkURLEncoded(raw []byte) error {
	q, err := url.ParseQuery(string(raw))
	if err != nil {
		return errInvalidBody
	}
	for k := range q {
		if hasTagField(k) {
			return errClientTags
		}
		if isRefusedParam(k) {
			return errClientParam
		}
	}
	return nil
}

func ambiguousHeader(v string) bool {
	for i := 0; i < len(v); i++ {
		if c := v[i]; c >= 0x80 || (c < 0x20 && c != '\t') || c == 0x7f {
			return true
		}
	}
	return false
}

// hasNameAndNameStar reports a Content-Disposition carrying both name= and
// name*= (parsers disagree on which wins).
func hasNameAndNameStar(cd string) bool {
	var plain, star bool
	for _, seg := range strings.Split(cd, ";")[1:] {
		k, _, _ := strings.Cut(seg, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "name" {
			plain = true
		}
		// name* and RFC 2231 continuations (name*0*, name*1) are all the
		// starred form.
		if strings.HasPrefix(k, "name*") {
			star = true
		}
	}
	return plain && star
}

// boundaryOf returns the multipart boundary, or "" when none can be found.
func boundaryOf(ct string) string {
	// Go keeps boundary and boundary* apart while other parsers merge or
	// prefer one, so any starred form leaves no boundary to trust.
	for _, p := range strings.Split(ct, ";")[1:] {
		if k, _, _ := strings.Cut(p, "="); strings.HasPrefix(strings.ToLower(strings.TrimSpace(k)), "boundary*") {
			return ""
		}
	}
	if _, params, err := mime.ParseMediaType(ct); err == nil {
		return params["boundary"]
	}
	// Strict parse failed (e.g. duplicate params): take the boundary=, but
	// not when there are several, since parsers disagree on which one wins.
	boundary, n := "", 0
	for _, p := range strings.Split(ct, ";")[1:] {
		if k, v, ok := strings.Cut(p, "="); ok && strings.EqualFold(strings.TrimSpace(k), "boundary") {
			if n == 0 {
				boundary = strings.Trim(strings.TrimSpace(v), `"`)
			}
			n++
		}
	}
	if n > 1 {
		return ""
	}
	return boundary
}

// checkMultipart refuses any part that names a tag-bearing field. Starlette
// ignores the disposition type, keeps the LAST Content-Disposition header and
// takes the last name param, while Go's FormName is stricter on all three, so
// every ambiguity (several headers, unparseable header, duplicate param, zero
// parts, a broken tail) is a 400 rather than a guess.
func checkMultipart(raw []byte, boundary string) error {
	if boundary == "" {
		return errInvalidBody
	}
	mr := multipart.NewReader(bytes.NewReader(raw), boundary)
	parts := 0
	for {
		p, err := mr.NextPart()
		if err == io.EOF && parts > 0 { //nolint:errorlint // a clean end is the bare io.EOF; Go wraps a truncated tail
			return nil
		}
		if err != nil {
			return errInvalidBody
		}
		parts++
		cd := p.Header["Content-Disposition"]
		_ = p.Close()
		if len(cd) != 1 {
			return errInvalidBody
		}
		_, params, err := mime.ParseMediaType(cd[0])
		if err != nil || hasNameAndNameStar(cd[0]) {
			return errInvalidBody
		}
		name := strings.TrimSpace(params["name"])
		if hasTagField(name) {
			return errClientTags
		}
		if isRefusedParam(name) {
			return errClientParam
		}
	}
}

// stripJSONTags drops the budget-tag keys from a JSON object body, touching
// only the objects that carried one (every other byte span is kept as-is).
func stripJSONTags(raw []byte) (out []byte, changed bool, err error) {
	if !json.Valid(raw) {
		return nil, false, errInvalidBody
	}
	// No legitimate /v1 or /gemini body is an array, string or number, and
	// Starlette may read a JSON string as a form: only an object passes.
	var top map[string]json.RawMessage
	if bytes.TrimSpace(raw)[0] != '{' || json.Unmarshal(raw, &top) != nil {
		return nil, false, errInvalidBody
	}
	changed, err = stripObjTags(top)
	if err != nil {
		return nil, false, err
	}
	// LiteLLM's A2A handler feeds the JSON-RPC body through the same
	// tag-merging path and lifts litellm params out of params.*, so the same
	// keys are stripped one level down.
	if pv, ok := top["params"]; ok {
		var params map[string]json.RawMessage
		if json.Unmarshal(pv, &params) == nil {
			pch, err := stripObjTags(params)
			if err != nil {
				return nil, false, err
			}
			if pch {
				nb, err := json.Marshal(params)
				if err != nil {
					return nil, false, err
				}
				top["params"] = nb
				changed = true
			}
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err = json.Marshal(top)
	return out, true, err
}

// stripObjTags removes "tags" from m and from its "metadata" /
// "litellm_metadata" objects (re-encoding those that changed), in place.
func stripObjTags(m map[string]json.RawMessage) (changed bool, err error) {
	if err := refuseParams(m); err != nil {
		return false, err
	}
	if _, ok := m["tags"]; ok {
		delete(m, "tags")
		changed = true
	}
	for _, k := range []string{"metadata", "litellm_metadata"} {
		v, ok := m[k]
		if !ok {
			continue
		}
		// LiteLLM json-parses a metadata value sent as a string.
		var str string
		isStr := json.Unmarshal(v, &str) == nil
		if isStr {
			v = json.RawMessage(str)
		}
		var sub map[string]json.RawMessage
		if json.Unmarshal(v, &sub) != nil {
			// A non-empty string LiteLLM could json-parse (Python accepts
			// NaN...) but Go cannot: refuse. Non-string values carry no tags.
			if isStr && strings.TrimSpace(str) != "" {
				return false, errInvalidBody
			}
			continue
		}
		for _, p := range refusedMetaParams {
			if _, ok := sub[p]; ok {
				return false, errClientParam
			}
		}
		if _, ok := sub["tags"]; !ok {
			continue
		}
		delete(sub, "tags")
		nb, err := json.Marshal(sub)
		if err != nil {
			return false, err
		}
		m[k] = nb
		changed = true
	}
	return changed, nil
}

// refuseParams returns errClientParam when m carries a refused field or a
// tools entry of type "mcp" (LiteLLM would call MCP servers on the caller's
// behalf outside the Environment's grants).
func refuseParams(m map[string]json.RawMessage) error {
	for _, k := range refusedParams {
		if _, ok := m[k]; ok {
			return errClientParam
		}
	}
	// LiteLLM reads fallbacks from an "extra_body" object too.
	var extra map[string]json.RawMessage
	if json.Unmarshal(m["extra_body"], &extra) == nil {
		for _, k := range refusedParams {
			if _, ok := extra[k]; ok {
				return errClientParam
			}
		}
	}
	var tools []json.RawMessage
	if json.Unmarshal(m["tools"], &tools) != nil {
		return nil
	}
	for _, raw := range tools {
		// Exact key: LiteLLM reads "type" case-sensitively, Go's struct
		// decoding would fold the case.
		var t map[string]json.RawMessage
		if json.Unmarshal(raw, &t) != nil {
			continue
		}
		var typ string
		if json.Unmarshal(t["type"], &typ) == nil && typ == "mcp" {
			return errClientParam
		}
	}
	return nil
}
