package vernieruri

import (
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

//go:embed testdata/vectors.json
var vectorsJSON []byte

type vector struct {
	Name      string          `json:"name"`
	Stage     string          `json:"stage"`
	Input     string          `json:"input"`
	Code      Code            `json:"code"`
	Parsed    *ParsedURI      `json:"parsed"`
	Action    *ActionURI      `json:"action"`
	Alias     *LegacyAlias    `json:"alias"`
	Display   string          `json:"display"`
	Ref       *ResourceRef    `json:"ref"`
	Canonical string          `json:"canonical"`
	Pinned    string          `json:"pinned"`
	Context   json.RawMessage `json:"context"`
	PinCode   Code            `json:"pin_code"`
}

func TestVectors(t *testing.T) {
	for _, v := range readVectors(t) {
		t.Run(v.Name, func(t *testing.T) {
			switch v.Stage {
			case "parse":
				testResourceVector(t, v)
			case "resolve", "read":
				// The package owns the syntax check for downstream fixtures.
				_, err := Parse(v.Input)
				checkCode(t, err, "")
			case "action":
				got, err := ParseAction(v.Input)
				checkCode(t, err, v.Code)
				if err == nil && !reflect.DeepEqual(&got, v.Action) {
					t.Fatalf("action = %#v, want %#v", got, v.Action)
				}
			case "legacy":
				got, err := ParseLegacy(v.Input)
				checkCode(t, err, v.Code)
				if err == nil && !reflect.DeepEqual(&got, v.Alias) {
					t.Fatalf("alias = %#v, want %#v", got, v.Alias)
				}
			default:
				t.Fatalf("unknown vector stage %q", v.Stage)
			}
		})
	}
}

func readVectors(t testing.TB) []vector {
	t.Helper()
	var vectors []vector
	decoder := json.NewDecoder(strings.NewReader(string(vectorsJSON)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&vectors); err != nil {
		t.Fatal(err)
	}
	return vectors
}

func testResourceVector(t *testing.T, v vector) {
	t.Helper()
	got, err := Parse(v.Input)
	checkCode(t, err, v.Code)
	if err != nil {
		return
	}
	if !reflect.DeepEqual(&got, v.Parsed) {
		t.Fatalf("parsed = %#v, want %#v", got, v.Parsed)
	}
	display, err := Display(got)
	if err != nil || display != v.Display {
		t.Fatalf("Display = %q, %v, want %q", display, err, v.Display)
	}
	if v.Ref == nil {
		return
	}
	canonical, err := Canonical(*v.Ref)
	if err != nil || canonical != v.Canonical {
		t.Fatalf("Canonical = %q, %v, want %q", canonical, err, v.Canonical)
	}
	pinned, err := Pinned(*v.Ref)
	checkCode(t, err, v.PinCode)
	if pinned != v.Pinned {
		t.Fatalf("Pinned = %q, want %q", pinned, v.Pinned)
	}
	for _, form := range []string{canonical, pinned} {
		if form == "" {
			continue
		}
		roundTrip, err := Parse(form)
		if err != nil || roundTrip.Kind != got.Kind || roundTrip.Revision != v.Ref.Revision ||
			!reflect.DeepEqual(roundTrip.ObjectID, got.ObjectID) {
			t.Fatalf("Parse(%q) = %#v, %v", form, roundTrip, err)
		}
	}
}

func checkCode(t testing.TB, got error, want Code) {
	t.Helper()
	if want == "" && got == nil {
		return
	}
	if want != "" && errors.Is(got, want) {
		return
	}
	t.Fatalf("error = %v, want %q", got, want)
}

func TestParseBounds(t *testing.T) {
	const prefix = "vernier://self/-/files/"
	bound := prefix + strings.Repeat("x", MaxURIBytes-len(prefix))
	for _, tc := range []struct {
		name, input string
		code        Code
	}{
		{"at byte limit", bound, ""},
		{"over byte limit", bound + "x", InvalidURI},
		{"deep namespace", "vernier://local/" + strings.Repeat("team/", 600) + "project/-/letters/1", ""},
		{"raw NUL", prefix + "file\x00", InvalidURI},
		{"raw invalid UTF-8", prefix + "\xff", InvalidURI},
		{"DNS label at limit", "vernier://" + strings.Repeat("a", 63) + ".example/-/files/a", ""},
		{"DNS label over limit", "vernier://" + strings.Repeat("a", 64) + ".example/-/files/a", InvalidURI},
		{"DNS name over limit", "vernier://" + strings.Repeat(strings.Repeat("a", 63)+".", 4) + "a/-/files/a", InvalidURI},
		{"maximum ID", "vernier://self/-/letters/9007199254740991", ""},
		{"ID above safe integer range", "vernier://self/-/letters/9007199254740992", InvalidURI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.input)
			checkCode(t, err, tc.code)
		})
	}
}

func TestCanonicalScopeAndRevision(t *testing.T) {
	const instance = "11111111-1111-4111-8111-111111111111"
	const project = "22222222-2222-4222-8222-222222222222"
	const channel = "726bd2aa5ae7017bd0ad69d09e783167"
	for _, tc := range []struct {
		name string
		ref  ResourceRef
		code Code
	}{
		{"internal project required", ResourceRef{InstanceID: instance, Kind: Task, ObjectID: ObjectID{Number: 1}}, InvalidURI},
		{"explicit repository required", ResourceRef{InstanceID: instance, ProjectID: project, Kind: File, ObjectID: ObjectID{Path: []string{"a"}}}, InvalidURI},
		{"channel cannot expose project", ResourceRef{ChannelID: channel, ProjectID: project, Kind: PublishedResult, ObjectID: ObjectID{Key: "a"}}, InvalidURI},
		{"channel only addresses results", ResourceRef{ChannelID: channel, Kind: Letter, ObjectID: ObjectID{Number: 1}}, InvalidURI},
		{"revision must match kind", ResourceRef{ChannelID: channel, Kind: PublishedResult, ObjectID: ObjectID{Key: "a"}, Revision: Revision{Kind: SignalRevision, Number: 1}}, InvalidURI},
		{"object fields must match kind", ResourceRef{ChannelID: channel, Kind: PublishedResult, ObjectID: ObjectID{Key: "a", Number: 1}}, InvalidURI},
		{"opaque ID cannot inject path", ResourceRef{ChannelID: channel, Kind: PublishedResult, ObjectID: ObjectID{Key: "a/revisions/3"}}, InvalidURI},
		{"current result cannot pin", ResourceRef{ChannelID: channel, Kind: PublishedResult, ObjectID: ObjectID{Key: "a"}}, RevisionUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Pinned(tc.ref)
			checkCode(t, err, tc.code)
		})
	}
}

func FuzzParse(f *testing.F) {
	for _, v := range readVectors(f) {
		f.Add(v.Input)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		parsed, err := Parse(raw)
		if err != nil {
			checkCode(t, err, InvalidURI)
			return
		}
		formatted, err := Display(parsed)
		if err != nil {
			t.Fatal("Display:", err)
		}
		again, err := Parse(formatted)
		if err != nil || !reflect.DeepEqual(parsed, again) {
			t.Fatalf("Parse(Display(Parse(%q))) = %#v, %v; want %#v", raw, again, err, parsed)
		}
		if _, err := ParseAction(raw); !errors.Is(err, InvalidURI) {
			t.Fatalf("resource also accepted as action: %v", err)
		}
		if _, err := ParseLegacy(raw); !errors.Is(err, InvalidURI) {
			t.Fatalf("resource also accepted as legacy alias: %v", err)
		}
	})
}
