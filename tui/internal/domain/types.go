// Package domain mirrors src/types.ts and ports the web app's pure data
// logic (day bucketing, mutation payloads). Field names and JSON tags match
// the PocketBase records exactly, so records decode straight into these.
//
// Date fields stay raw strings, exactly as PocketBase sends them
// ("2025-09-24 07:30:00.000Z"), the same as the TS types. Parse at the edge.
package domain

type (
	HouseholdID = string
	MemberID    = string
	TaskID      = string
	UserID      = string
)

// Household is a vandag_households record. The UI calls it a space; the name
// stays because the type mirrors the database.
type Household struct {
	ID   HouseholdID `json:"id"`
	Name string      `json:"name"`
	// Timezone is an IANA name, e.g. "Europe/Amsterdam". Day bucketing uses
	// this, never the machine's local zone.
	Timezone string `json:"timezone"`
	Created  string `json:"created"`
	Updated  string `json:"updated"`
}

// AuthUser is the subset of the users auth record the client needs.
type AuthUser struct {
	ID        UserID      `json:"id"`
	Email     string      `json:"email"`
	Household HouseholdID `json:"household"`
	Created   string      `json:"created"`
	Updated   string      `json:"updated"`
}

type MemberRole string

const (
	RoleAdult MemberRole = "adult"
	RoleChild MemberRole = "child"
)

// Member is a vandag_members record.
type Member struct {
	ID        MemberID    `json:"id"`
	Household HouseholdID `json:"household"`
	Name      string      `json:"name"`
	Color     string      `json:"color,omitempty"`
	Initial   string      `json:"initial,omitempty"`
	Role      MemberRole  `json:"role,omitempty"`
	// User links a member to a login. Empty = profile with no own login.
	User    UserID `json:"user,omitempty"`
	Sort    int    `json:"sort,omitempty"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

type (
	TaskType   string
	TaskStatus string
	TaskSource string
)

const (
	TypeTask  TaskType = "task"
	TypeChore TaskType = "chore"
	TypeEvent TaskType = "event"

	StatusOpen TaskStatus = "open"
	StatusDone TaskStatus = "done"

	SourceManual   TaskSource = "manual"
	SourceCalendar TaskSource = "calendar"
)

// Completion records one assignee finishing their part of a multi-assign task.
type Completion struct {
	Member MemberID `json:"member"`
	DoneAt string   `json:"done_at"`
}

// Task is a vandag_tasks record. See src/types.ts for field semantics:
//   - Assignee empty = inbox pool; len > 1 = multi-assign (each completes
//     their own part via CompletedBy; Status is then derived "done by all").
//   - Due empty = no date; Due set + AllDay = "anytime" on that day.
type Task struct {
	ID          TaskID       `json:"id"`
	Household   HouseholdID  `json:"household"`
	Title       string       `json:"title"`
	Notes       string       `json:"notes,omitempty"`
	Assignee    []MemberID   `json:"assignee"`
	CreatedBy   MemberID     `json:"created_by,omitempty"`
	Due         string       `json:"due,omitempty"`
	AllDay      bool         `json:"all_day,omitempty"`
	Type        TaskType     `json:"type,omitempty"`
	Status      TaskStatus   `json:"status"`
	DoneAt      string       `json:"done_at,omitempty"`
	CompletedBy []Completion `json:"completed_by,omitempty"`
	Recurrence  string       `json:"recurrence,omitempty"`
	SeriesID    string       `json:"series_id,omitempty"`
	Rotation    []MemberID   `json:"rotation,omitempty"`
	Source      TaskSource   `json:"source,omitempty"`
	Created     string       `json:"created"`
	Updated     string       `json:"updated"`
}
