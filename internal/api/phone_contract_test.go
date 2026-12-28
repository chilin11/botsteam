package api

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// The APK is installed and upgraded separately from the desktop app, so phones in
// use keep reading the fields and routes recorded in this file. Fields and routes
// may be added freely. Removing, renaming or retyping one breaks installed phones:
// keep the old field beside the new one instead of editing the record.
const phoneContractFile = "testdata/phone_contract.json"

var updatePhoneContract = flag.Bool("update-phone-contract", false, "record fields and routes the phone newly reads")

type phoneContract struct {
	Routes []string                     `json:"routes"`
	Fields map[string]map[string]string `json:"fields"` // Go type -> JSON field -> JSON kind
}

// phonePayloads are the typed payloads of the routes the phone reads.
var phonePayloads = []any{
	core.Attachment{}, core.Conversation{}, core.ConversationUsage{}, core.Employee{}, core.Event{}, core.LoopJob{},
	core.Project{}, core.Skill{}, core.Task{}, core.TurnUsage{}, core.Workflow{},
	engine.UserQuestion{}, permissions.PolicyState{}, permissions.Request{}, piruntime.ModelInfo{}, piruntime.SessionStats{},
	store.ConversationActivity{}, store.ConversationTaskPage{}, store.Draft{}, store.HistoryPage{}, store.PlanResponse{},
	store.RecentConversation{}, store.RecentStatus{}, store.TaskNotificationPage{},
	notificationInbox{}, sshConnectionView{}, turnReview{},
	mobileSession{}, mobileSync{}, mobileOpen{}, mobileCheckpoint{}, mobileThinkingPage{}, thinkingSummary{},
}

func jsonKind(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return "any"
	}
	if t.Implements(reflect.TypeFor[json.Marshaler]()) || reflect.PointerTo(t).Implements(reflect.TypeFor[json.Marshaler]()) {
		if t.String() == "time.Time" {
			return "string"
		}
		return "custom"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string"
		}
		return "array"
	case reflect.Struct, reflect.Map:
		return "object"
	case reflect.Interface:
		return "any"
	default:
		return "number"
	}
}

// collectFields records a struct's JSON fields and, for our own types, those of
// the structs nested inside it.
func collectFields(t reflect.Type, out map[string]map[string]string) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t.Name() == "" || !strings.HasPrefix(t.PkgPath(), "botsteam/") || out[t.String()] != nil {
		return
	}
	fields := map[string]string{}
	out[t.String()] = fields
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || !f.IsExported() || f.Anonymous && name == "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		fields[name] = jsonKind(f.Type)
		collectFields(f.Type, out)
	}
}

func currentPhoneFields() map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, value := range phonePayloads {
		collectFields(reflect.TypeOf(value), out)
	}
	return out
}

func phoneSources(t *testing.T) string {
	t.Helper()
	files, _ := filepath.Glob("../../android/app/src/main/java/com/chi/botsteam/android/*.java")
	if len(files) == 0 {
		t.Fatal("Android sources not found")
	}
	var all strings.Builder
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(raw)
	}
	return all.String()
}

func TestPhoneContractKeepsReleasedFieldsAndRoutes(t *testing.T) {
	raw, err := os.ReadFile(phoneContractFile)
	if err != nil {
		t.Fatal(err)
	}
	var want phoneContract
	if err = json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	current := currentPhoneFields()
	if *updatePhoneContract { // additive: a recorded field never leaves by updating
		source := phoneSources(t)
		for name, fields := range current {
			for field, kind := range fields {
				if want.Fields[name][field] != "" || !strings.Contains(source, `"`+field+`"`) {
					continue
				}
				if want.Fields == nil {
					want.Fields = map[string]map[string]string{}
				}
				if want.Fields[name] == nil {
					want.Fields[name] = map[string]string{}
				}
				want.Fields[name][field] = kind
			}
		}
		if raw, err = json.MarshalIndent(want, "", "  "); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(phoneContractFile, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, fields := range want.Fields {
		for field, kind := range fields {
			if got := current[name][field]; got != kind {
				t.Errorf("%s.%s was %s, now %q: installed phones still read it; add a new field and keep this one", name, field, kind, got)
			}
		}
	}

	server := NewServer(nil, nil, nil, t.TempDir())
	for _, route := range want.Routes {
		method, path, _ := strings.Cut(route, " ")
		request := httptest.NewRequest(method, regexp.MustCompile(`\{\w+\}`).ReplaceAllString(path, "x"), http.NoBody)
		if _, pattern := server.mux.Handler(request); pattern != route && pattern != path { // some handlers check the method themselves
			t.Errorf("%s is served by %q: installed phones still call it", route, pattern)
		}
	}
}
