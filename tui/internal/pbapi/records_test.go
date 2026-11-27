package pbapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"vandag/tui/internal/domain"
)

// realTaskJSON is a PocketBase record as the server really sends it, with the
// empty-string, null and empty-array edge cases.
const realTaskJSON = `{
  "collectionId": "pbc_tasks",
  "collectionName": "vandag_tasks",
  "id": "t1abc234def5678",
  "household": "h1abc234def5678",
  "title": "Empty dishwasher",
  "notes": "",
  "assignee": [],
  "created_by": "m1abc234def5678",
  "due": "",
  "all_day": false,
  "type": "chore",
  "status": "open",
  "done_at": "",
  "completed_by": null,
  "recurrence": "",
  "series_id": "",
  "rotation": [],
  "source": "manual",
  "created": "2026-11-20 08:30:00.000Z",
  "updated": "2026-11-20 08:30:00.000Z"
}`

// recorder is an httptest server that records each request and replies with
// a fixed status and body.
type recorder struct {
	mu     sync.Mutex
	calls  []recordedCall
	status int
	reply  string
}

type recordedCall struct {
	method string
	url    string // path plus raw query
	auth   string
	body   string
}

func newRecorder(t *testing.T, status int, reply string) (*recorder, *Client) {
	t.Helper()
	rec := &recorder{status: status, reply: reply}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.calls = append(rec.calls, recordedCall{
			method: r.Method,
			url:    r.URL.RequestURI(),
			auth:   r.Header.Get("Authorization"),
			body:   string(b),
		})
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.status)
		_, _ = io.WriteString(w, rec.reply)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL)
	c.Token = "tok-123"
	return rec, c
}

func TestListTasksPaginates(t *testing.T) {
	var mu sync.Mutex
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pages = append(pages, r.URL.RequestURI())
		mu.Unlock()
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		// Three pages of one item each, each id distinct.
		fmt.Fprintf(w, `{"page":%d,"perPage":500,"totalPages":3,"totalItems":3,"items":[{"id":"t%d","household":"h","title":"x","assignee":[],"status":"open","created":"","updated":""}]}`, page, page)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL)

	got, err := c.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d tasks, want 3", len(got))
	}
	for i, tk := range got {
		if want := fmt.Sprintf("t%d", i+1); tk.ID != want {
			t.Errorf("task %d id = %q, want %q", i, tk.ID, want)
		}
	}
	want := []string{
		"/api/collections/vandag_tasks/records?page=1&perPage=500",
		"/api/collections/vandag_tasks/records?page=2&perPage=500",
		"/api/collections/vandag_tasks/records?page=3&perPage=500",
	}
	if !reflect.DeepEqual(pages, want) {
		t.Fatalf("requests = %v, want %v", pages, want)
	}
}

func TestListMembersSortsAndPaginates(t *testing.T) {
	var urls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		urls = append(urls, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "1" {
			_, _ = io.WriteString(w, `{"page":1,"totalPages":2,"items":[{"id":"m1","name":"Ana","sort":1}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"page":2,"totalPages":2,"items":[{"id":"m2","name":"Ben","sort":2}]}`)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL)

	got, err := c.ListMembers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "m1" || got[1].ID != "m2" {
		t.Fatalf("members = %+v", got)
	}
	wantURL := []string{
		"/api/collections/vandag_members/records?page=1&perPage=500&sort=sort",
		"/api/collections/vandag_members/records?page=2&perPage=500&sort=sort",
	}
	if !reflect.DeepEqual(urls, wantURL) {
		t.Fatalf("urls = %v, want %v", urls, wantURL)
	}
}

func TestListStopsOnEmptyPage(t *testing.T) {
	// A server that reports totalPages=0 must not loop forever.
	rec, c := newRecorder(t, 200, `{"page":1,"totalPages":0,"items":[]}`)
	got, err := c.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || len(rec.calls) != 1 {
		t.Fatalf("got %d tasks in %d requests, want 0 in 1", len(got), len(rec.calls))
	}
}

func TestAuthorizationHeaderSent(t *testing.T) {
	rec, c := newRecorder(t, 200, `{"page":1,"totalPages":1,"items":[]}`)
	if _, err := c.ListTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec.calls[0].auth != "tok-123" {
		t.Fatalf("Authorization = %q, want tok-123", rec.calls[0].auth)
	}
}

func TestAuthorizationHeaderOmittedWhenSignedOut(t *testing.T) {
	rec, c := newRecorder(t, 200, `{"page":1,"totalPages":1,"items":[]}`)
	c.Token = ""
	if _, err := c.ListTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec.calls[0].auth != "" {
		t.Fatalf("Authorization = %q, want none", rec.calls[0].auth)
	}
}

func TestGetTask(t *testing.T) {
	rec, c := newRecorder(t, 200, `{"id":"t1","title":"Pack bags","assignee":["m1","m2"],"status":"open","completed_by":[{"member":"m2","done_at":"2025-11-26 08:00:00.000Z"}],"created":"","updated":""}`)
	task, err := c.GetTask(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != "t1" || len(task.CompletedBy) != 1 || task.CompletedBy[0].Member != "m2" {
		t.Fatalf("task = %+v", task)
	}
	if rec.calls[0].method != http.MethodGet || rec.calls[0].url != "/api/collections/vandag_tasks/records/t1" {
		t.Fatalf("call = %+v", rec.calls[0])
	}
}

func TestGetHousehold(t *testing.T) {
	rec, c := newRecorder(t, 200, `{"id":"h1","name":"Home","timezone":"Europe/Amsterdam","created":"","updated":""}`)
	h, err := c.GetHousehold(context.Background(), "h1")
	if err != nil {
		t.Fatal(err)
	}
	if h.ID != "h1" || h.Timezone != "Europe/Amsterdam" {
		t.Fatalf("household = %+v", h)
	}
	if rec.calls[0].method != http.MethodGet || rec.calls[0].url != "/api/collections/vandag_households/records/h1" {
		t.Fatalf("call = %+v", rec.calls[0])
	}
}

func TestCreateTask(t *testing.T) {
	rec, c := newRecorder(t, 200, realTaskJSON)
	payload := map[string]any{"title": "Empty dishwasher", "status": "open", "due": nil}
	task, err := c.CreateTask(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != "t1abc234def5678" || task.Title != "Empty dishwasher" {
		t.Fatalf("task = %+v", task)
	}
	call := rec.calls[0]
	if call.method != http.MethodPost || call.url != "/api/collections/vandag_tasks/records" {
		t.Fatalf("call = %+v", call)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(call.body), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, payload) {
		t.Fatalf("body = %s, want %v", call.body, payload)
	}
}

func TestUpdateTask(t *testing.T) {
	rec, c := newRecorder(t, 200, realTaskJSON)
	patch := map[string]any{"status": "done", "done_at": "2026-11-26T09:15:04.123Z"}
	if _, err := c.UpdateTask(context.Background(), "t1abc234def5678", patch); err != nil {
		t.Fatal(err)
	}
	call := rec.calls[0]
	if call.method != http.MethodPatch || call.url != "/api/collections/vandag_tasks/records/t1abc234def5678" {
		t.Fatalf("call = %+v", call)
	}
	var got map[string]any
	_ = json.Unmarshal([]byte(call.body), &got)
	if !reflect.DeepEqual(got, patch) {
		t.Fatalf("body = %s", call.body)
	}
}

func TestUpdateTaskSendsExplicitNull(t *testing.T) {
	rec, c := newRecorder(t, 200, realTaskJSON)
	if _, err := c.UpdateTask(context.Background(), "t1", map[string]any{"done_at": nil}); err != nil {
		t.Fatal(err)
	}
	if rec.calls[0].body != `{"done_at":null}` {
		t.Fatalf("body = %s", rec.calls[0].body)
	}
}

func TestDeleteTask(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/api/collections/vandag_tasks/records/t1" {
			http.Error(w, "bad route", http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	if err := New(srv.URL).DeleteTask(context.Background(), "t1"); err != nil {
		t.Fatal(err)
	}
}

func TestPathSegmentsAreEscaped(t *testing.T) {
	rec, c := newRecorder(t, 200, realTaskJSON)
	if _, err := c.UpdateTask(context.Background(), "a/b c", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if got := rec.calls[0].url; got != "/api/collections/vandag_tasks/records/a%2Fb%20c" {
		t.Fatalf("url = %q", got)
	}
}

func TestNotFoundIsAPIError(t *testing.T) {
	_, c := newRecorder(t, 404, `{"code":404,"message":"The requested resource wasn't found.","error":"not_found"}`)
	_, err := c.UpdateTask(context.Background(), "missing", map[string]any{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.Status != 404 || apiErr.Code != "not_found" {
		t.Fatalf("APIError = %+v", apiErr)
	}
}

func TestDecodeRealisticRecord(t *testing.T) {
	_, c := newRecorder(t, 200, `{"page":1,"totalPages":1,"items":[`+realTaskJSON+`]}`)
	tasks, err := c.ListTasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("got %d tasks", len(tasks))
	}
	tk := tasks[0]
	checks := []struct {
		name string
		ok   bool
	}{
		{"due empty string", tk.Due == ""},
		{"completed_by null is nil", tk.CompletedBy == nil},
		{"assignee [] is empty", len(tk.Assignee) == 0},
		{"rotation [] is empty", len(tk.Rotation) == 0},
		{"status open", tk.Status == domain.StatusOpen},
		{"type chore", tk.Type == domain.TypeChore},
		{"created_by", tk.CreatedBy == "m1abc234def5678"},
		{"household", tk.Household == "h1abc234def5678"},
	}
	for _, ch := range checks {
		if !ch.ok {
			t.Errorf("%s: task = %+v", ch.name, tk)
		}
	}
}

func TestDecodeRecordWithCompletions(t *testing.T) {
	rec := `{"id":"t2","household":"h","title":"Bins","assignee":["m1","m2"],"due":"2026-11-27 00:00:00.000Z","all_day":true,
	  "status":"open","done_at":null,"completed_by":[{"member":"m1","done_at":"2026-11-26 09:00:00.000Z"}],
	  "created":"","updated":""}`
	_, c := newRecorder(t, 200, rec)
	tk, err := c.UpdateTask(context.Background(), "t2", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tk.Assignee) != 2 || len(tk.CompletedBy) != 1 || tk.CompletedBy[0].Member != "m1" || !tk.AllDay {
		t.Fatalf("task = %+v", tk)
	}
}

func TestAPIErrorIDExists(t *testing.T) {
	body := `{"status":400,"message":"Failed to create record.","data":{"id":{"code":"validation_not_unique","message":"The value must be unique."}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := New(srv.URL)
	_, err := c.CreateTask(context.Background(), map[string]any{"id": "abcdefghij01234", "title": "x"})
	var ae *APIError
	if !errors.As(err, &ae) || !ae.IDExists() {
		t.Fatalf("err = %#v", err)
	}
	if (&APIError{Status: 400, Fields: map[string]FieldError{"title": {Code: "validation_required"}}}).IDExists() {
		t.Fatal("a title error is not an id conflict")
	}
	if (&APIError{Status: 500, Fields: map[string]FieldError{"id": {Code: "validation_not_unique"}}}).IDExists() {
		t.Fatal("only a 400")
	}
	var nilErr *APIError
	if nilErr.IDExists() {
		t.Fatal("nil")
	}
}
