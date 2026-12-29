package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// verifyTypeFirstInEveryObject walks a JSON document token-by-token and returns
// an error if any JSON object contains "__type" at a position other than first.
func verifyTypeFirstInEveryObject(raw []byte) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	typeCount, err := walkJSONValue(dec, "$")
	if err != nil {
		return typeCount, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return typeCount, fmt.Errorf("unexpected trailing token: %v", err)
	}
	return typeCount, nil
}

func walkJSONValue(dec *json.Decoder, path string) (int, error) {
	tok, err := dec.Token()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return 0, nil
	}
	switch delim {
	case '{':
		return walkJSONObject(dec, path)
	case '[':
		return walkJSONArray(dec, path)
	default:
		return 0, fmt.Errorf("%s: unexpected delimiter %q", path, delim)
	}
}

func walkJSONObject(dec *json.Decoder, path string) (int, error) {
	typeCount := 0
	keyIndex := 0
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return typeCount, fmt.Errorf("%s: key: %w", path, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return typeCount, fmt.Errorf("%s: expected string key, got %T", path, keyTok)
		}
		if key == owaTypeKey {
			if keyIndex != 0 {
				return typeCount, fmt.Errorf("%s: key %q appeared at index %d instead of 0", path, owaTypeKey, keyIndex)
			}
			typeCount++
		}
		nested, err := walkJSONValue(dec, path+"."+key)
		if err != nil {
			return typeCount, err
		}
		typeCount += nested
		keyIndex++
	}
	if _, err := dec.Token(); err != nil {
		return typeCount, fmt.Errorf("%s: closing brace: %w", path, err)
	}
	return typeCount, nil
}

func walkJSONArray(dec *json.Decoder, path string) (int, error) {
	typeCount := 0
	for idx := 0; dec.More(); idx++ {
		nested, err := walkJSONValue(dec, fmt.Sprintf("%s[%d]", path, idx))
		if err != nil {
			return typeCount, err
		}
		typeCount += nested
	}
	if _, err := dec.Token(); err != nil {
		return typeCount, fmt.Errorf("%s: closing bracket: %w", path, err)
	}
	return typeCount, nil
}

func TestMarshalOWAJSONKeyOrderAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("places_type_first_and_sorts_remaining_keys", func(t *testing.T) {
		input := map[string]any{
			"Z":      3,
			"Header": map[string]any{"B": "two", "__type": "Hdr:#Exchange", "A": "one"},
			"0":      true,
			"__type": "Req:#Exchange",
			"Body":   nil,
		}
		raw, err := marshalOWAJSON(input)
		if err != nil {
			t.Fatalf("marshalOWAJSON: %v", err)
		}
		want := `{"__type":"Req:#Exchange","0":true,"Body":null,"Header":{"__type":"Hdr:#Exchange","A":"one","B":"two"},"Z":3}`
		if string(raw) != want {
			t.Fatalf("got:\n%s\nwant:\n%s", string(raw), want)
		}
	})

	t.Run("handles_type_only_no_type_empty_and_nil_containers", func(t *testing.T) {
		cases := []struct {
			name string
			in   any
			want string
		}{
			{"type_only", map[string]any{"__type": "Only:#Exchange"}, `{"__type":"Only:#Exchange"}`},
			{"without_type", map[string]any{"b": 2, "a": 1}, `{"a":1,"b":2}`},
			{"empty_map", map[string]any{}, `{}`},
			{"nil_map", map[string]any(nil), `null`},
			{"empty_slice", []any{}, `[]`},
			{"nil_slice", []any(nil), `null`},
			{"typed_map_slice", []map[string]any{{"Id": "1", "__type": "ItemId:#Exchange"}}, `[{"__type":"ItemId:#Exchange","Id":"1"}]`},
			{"nil_typed_map_slice", []map[string]any(nil), `null`},
			{"top_nil", nil, `null`},
		}
		for _, tc := range cases {
			raw, err := marshalOWAJSON(tc.in)
			if err != nil {
				t.Fatalf("%s: marshalOWAJSON: %v", tc.name, err)
			}
			if string(raw) != tc.want {
				t.Fatalf("%s: got %s, want %s", tc.name, string(raw), tc.want)
			}
		}
	})

	t.Run("escapes_keys_and_values_and_roundtrips", func(t *testing.T) {
		input := map[string]any{
			"__type":   `Type"With\Quotes:#Exchange`,
			"k\"quote": "привет\nмир",
		}
		raw, err := marshalOWAJSON(input)
		if err != nil {
			t.Fatalf("marshalOWAJSON: %v", err)
		}
		if _, err := verifyTypeFirstInEveryObject(raw); err != nil {
			t.Fatalf("verifyTypeFirstInEveryObject: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if !reflect.DeepEqual(decoded, input) {
			t.Fatalf("roundtrip mismatch: got %#v, want %#v", decoded, input)
		}
	})

	t.Run("propagates_marshal_error", func(t *testing.T) {
		if _, err := marshalOWAJSON(map[string]any{"__type": "Bad:#Exchange", "Val": math.NaN()}); err == nil {
			t.Fatal("expected error for NaN value")
		}
		if _, err := marshalOWAJSON([]any{func() {}}); err == nil {
			t.Fatal("expected error for func value in slice")
		}
	})
}

func TestMarshalOWAJSONNestedFindItemPayload(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"__type": "FindItemJsonRequest:#Exchange",
		"Header": map[string]any{
			"__type":               "JsonRequestHeaders:#Exchange",
			"RequestServerVersion": owaRequestServerVer,
			"TimeZoneContext": map[string]any{
				"__type": "TimeZoneContext:#Exchange",
				"TimeZoneDefinition": map[string]any{
					"__type": "TimeZoneDefinitionType:#Exchange",
					"Id":     DefaultTimezone,
				},
			},
		},
		"Body": map[string]any{
			"__type": "FindItemRequest:#Exchange",
			"ItemShape": map[string]any{
				"__type":               "ItemResponseShape:#Exchange",
				"BaseShape":            "IdOnly",
				"AdditionalProperties": []any{owaProp("Subject"), owaProp("From")},
			},
			"ParentFolderIds": []any{map[string]any{"__type": "DistinguishedFolderId:#Exchange", "Id": "inbox"}},
			"Paging": map[string]any{
				"__type":             "IndexedPageView:#Exchange",
				"BasePoint":          "Beginning",
				"Offset":             0,
				"MaxEntriesReturned": 20,
			},
			"SortOrder": []any{
				map[string]any{"__type": "SortResults:#Exchange", "Order": "Descending", "Path": owaProp("DateTimeReceived")},
			},
			"Restriction": map[string]any{
				"__type": "RestrictionType:#Exchange",
				"Item": map[string]any{
					"__type":                "Contains:#Exchange",
					"ContainmentMode":       "Substring",
					"ContainmentComparison": "IgnoreCase",
					"Item":                  owaProp("Subject"),
					"Constant":              map[string]any{"__type": "Constant:#Exchange", "Value": "invoice"},
				},
			},
		},
	}

	// Confirm standard encoding/json violates WCF's "__type first" requirement.
	stdRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if _, err := verifyTypeFirstInEveryObject(stdRaw); err == nil {
		t.Fatal("expected encoding/json to place __type after uppercase keys")
	}

	owaRaw, err := marshalOWAJSON(payload)
	if err != nil {
		t.Fatalf("marshalOWAJSON: %v", err)
	}
	count, err := verifyTypeFirstInEveryObject(owaRaw)
	if err != nil {
		t.Fatalf("verifyTypeFirstInEveryObject(marshalOWAJSON): %v", err)
	}
	if count != 16 {
		t.Fatalf("expected 16 polymorphic objects with __type, got %d", count)
	}

	var gotDecoded, wantDecoded any
	if err := json.Unmarshal(owaRaw, &gotDecoded); err != nil {
		t.Fatalf("unmarshal owaRaw: %v", err)
	}
	if err := json.Unmarshal(stdRaw, &wantDecoded); err != nil {
		t.Fatalf("unmarshal stdRaw: %v", err)
	}
	if !reflect.DeepEqual(gotDecoded, wantDecoded) {
		t.Fatalf("semantic JSON mismatch between marshalOWAJSON and encoding/json")
	}
}

func TestFormatOWAServiceHTTPError(t *testing.T) {
	t.Parallel()

	t.Run("without_header_preserves_base_format", func(t *testing.T) {
		err := formatOWAServiceHTTPError("FindFolder", http.StatusInternalServerError, "", "top-secret")
		if err.Kind != ErrorKindUpstream || err.StatusCode != http.StatusInternalServerError {
			t.Fatalf("unexpected error metadata: %+v", err)
		}
		if err.Message != "OWA action FindFolder вернул HTTP 500" {
			t.Fatalf("unexpected message: %q", err.Message)
		}
	})

	t.Run("includes_sanitized_owa_error_and_scrubs_secrets", func(t *testing.T) {
		rawHeader := "System.Runtime.Serialization.SerializationException\r\npass=my-secret-pw canary=canary-xyz\x00"
		err := formatOWAServiceHTTPError("FindItem", http.StatusInternalServerError, rawHeader, "my-secret-pw", "canary-xyz")
		if err.Kind != ErrorKindUpstream || err.StatusCode != http.StatusInternalServerError {
			t.Fatalf("unexpected error metadata: %+v", err)
		}
		if !strings.Contains(err.Message, "X-OWA-Error=System.Runtime.Serialization.SerializationException") {
			t.Fatalf("expected X-OWA-Error diagnostic in message, got %q", err.Message)
		}
		for _, forbidden := range []string{"my-secret-pw", "canary-xyz", "\r", "\n", "\x00"} {
			if strings.Contains(err.Message, forbidden) {
				t.Fatalf("message leaked forbidden token %q: %q", forbidden, err.Message)
			}
		}
	})

	t.Run("auth_status_and_length_cap", func(t *testing.T) {
		longHeader := strings.Repeat("E", maxOWAErrorDiagRune+80)
		err401 := formatOWAServiceHTTPError("GetItem", http.StatusUnauthorized, longHeader)
		err403 := formatOWAServiceHTTPError("GetItem", http.StatusForbidden, "AccessDeniedException")
		if err401.Kind != ErrorKindAuth || err403.Kind != ErrorKindAuth {
			t.Fatalf("expected auth kind for 401/403, got %q / %q", err401.Kind, err403.Kind)
		}
		if len(err401.Message) > len("OWA action GetItem вернул HTTP 401 (X-OWA-Error=)")+maxOWAErrorDiagRune {
			t.Fatalf("expected X-OWA-Error to be truncated, got len=%d: %q", len(err401.Message), err401.Message)
		}
	})
}

func TestOWAClientWireJSONTypeFirstAndOWAErrorDiagnostic(t *testing.T) {
	t.Parallel()

	const (
		secretPass   = "wire-secret-pass-42"
		secretCanary = "wire-canary-token-99"
	)

	var failAction string
	var failHeader string
	checkedCalls := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/owa/":
			http.SetCookie(w, &http.Cookie{Name: owaCanaryCookieName, Value: secretCanary, Path: "/"})
			w.WriteHeader(http.StatusOK)
		case "/owa/service.svc":
			action := r.URL.Query().Get("action")
			rawBody, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read error", http.StatusInternalServerError)
				return
			}
			typeCount, err := verifyTypeFirstInEveryObject(rawBody)
			if err != nil || typeCount == 0 {
				w.Header().Set("X-OWA-Error", "System.Runtime.Serialization.SerializationException")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			checkedCalls++
			if action == failAction {
				if failHeader != "" {
					w.Header().Set("X-OWA-Error", failHeader)
				}
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			var req map[string]any
			_ = json.Unmarshal(rawBody, &req)
			writeMockOWAResponse(t, w, action, asMap(req["Body"]), nil)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cfg, err := parseConfigWithOptions(map[string]any{
		"base_url": srv.URL,
		"username": `CORP\alice`,
	}, map[string]string{"password": secretPass}, true)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	client, err := NewOWAClient(cfg)
	if err != nil {
		t.Fatalf("NewOWAClient: %v", err)
	}
	defer client.Close()

	ctx := context.Background()
	if _, err := client.ListFolders(ctx); err != nil {
		t.Fatalf("ListFolders: %v", err)
	}
	if _, err := client.ListRecent(ctx, "inbox", 10, 0); err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	if _, err := client.SearchMessages(ctx, "inbox", "audit", "subject", 5); err != nil {
		t.Fatalf("SearchMessages: %v", err)
	}
	if _, err := client.GetMessage(ctx, "m1"); err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if _, err := client.ListCalendar(ctx, "2026-04-01", "2026-04-07"); err != nil {
		t.Fatalf("ListCalendar: %v", err)
	}
	if checkedCalls != 5 {
		t.Fatalf("expected 5 verified service.svc calls, got %d", checkedCalls)
	}

	failAction = "FindFolder"
	failHeader = "Microsoft.Exchange.Data.Storage.ConnectionFailedTransientException; pw=" + secretPass + "; c=" + secretCanary
	_, err = client.ListFolders(ctx)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.Kind != ErrorKindUpstream || apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
	if !strings.Contains(apiErr.Message, "X-OWA-Error=Microsoft.Exchange.Data.Storage.ConnectionFailedTransientException") {
		t.Fatalf("expected X-OWA-Error in message, got %q", apiErr.Message)
	}
	if strings.Contains(apiErr.Message, secretPass) || strings.Contains(apiErr.Message, secretCanary) {
		t.Fatalf("APIError leaked secrets: %q", apiErr.Message)
	}
}
