// Package migrations holds versioned goose Go migrations.
// Snapshot structs are frozen per version (ADR-0003); see
// docs/plan/system-design.md 1.1-1.3 for the v1 column definitions.
package migrations

import "time"

// s1User maps the users table (system-design 1.1).
type s1User struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	Email           string     `gorm:"column:email;size:255;uniqueIndex;not null"`
	PasswordHash    string     `gorm:"column:password_hash;size:255;not null"`
	Role            string     `gorm:"column:role;size:16;not null;default:user"`
	Status          string     `gorm:"column:status;size:16;not null;default:pending"`
	EmailVerifiedAt *time.Time `gorm:"column:email_verified_at"`
	QuotaMaxTokens  *int       `gorm:"column:quota_max_tokens"`
	QuotaMaxHolds   *int       `gorm:"column:quota_max_holds"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt       time.Time  `gorm:"column:updated_at;not null"`
}

func (s1User) TableName() string { return "users" }

// s1EmailCode maps the email_codes table (verification codes).
type s1EmailCode struct {
	ID         string     `gorm:"column:id;size:36;primaryKey"`
	UserID     string     `gorm:"column:user_id;size:36;index;not null"`
	CodeHash   string     `gorm:"column:code_hash;size:255;not null"`
	Attempts   int        `gorm:"column:attempts;not null;default:0"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}

func (s1EmailCode) TableName() string { return "email_codes" }

func (s1PasswordReset) TableName() string { return "password_resets" }

// s1LoginSession maps the login_sessions table (one row per login device).
type s1LoginSession struct {
	ID           string     `gorm:"column:id;size:36;primaryKey"`
	UserID       string     `gorm:"column:user_id;size:36;index;not null"`
	FamilyID     string     `gorm:"column:family_id;size:36;index;not null"`
	RefreshHash  string     `gorm:"column:refresh_hash;size:64;uniqueIndex;not null"`
	UserAgent    string     `gorm:"column:user_agent;size:512;not null"`
	IP           string     `gorm:"column:ip;size:64;not null"`
	LastSeenAt   time.Time  `gorm:"column:last_seen_at;not null"`
	ExpiresAt    time.Time  `gorm:"column:expires_at;not null"`
	RevokedAt    *time.Time `gorm:"column:revoked_at"`
	RevokeReason string     `gorm:"column:revoke_reason;size:64;not null;default:''"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null"`
}

func (s1LoginSession) TableName() string { return "login_sessions" }

// s1PasswordReset maps the password_resets table.
type s1PasswordReset struct {
	ID         string     `gorm:"column:id;size:36;primaryKey"`
	UserID     string     `gorm:"column:user_id;size:36;index;not null"`
	TokenHash  string     `gorm:"column:token_hash;size:64;uniqueIndex;not null"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt *time.Time `gorm:"column:consumed_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}

// s1APIToken maps the api_tokens table.
type s1APIToken struct {
	ID         string     `gorm:"column:id;size:36;primaryKey"`
	UserID     string     `gorm:"column:user_id;size:36;index;not null"`
	Name       string     `gorm:"column:name;size:64;not null"`
	PublicID   string     `gorm:"column:public_id;size:16;uniqueIndex;not null"`
	SecretHash []byte     `gorm:"column:secret_hash;not null"`
	Purpose    string     `gorm:"column:purpose;size:16;not null;default:hooks"`
	LastUsedAt *time.Time `gorm:"column:last_used_at"`
	LastUsedIP string     `gorm:"column:last_used_ip;size:64;not null;default:''"`
	RevokedAt  *time.Time `gorm:"column:revoked_at"`
	ExpiresAt  *time.Time `gorm:"column:expires_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}

func (s1APIToken) TableName() string { return "api_tokens" }

// s1ClaudeSession maps the claude_sessions table.
type s1ClaudeSession struct {
	ID                string     `gorm:"column:id;size:36;primaryKey"`
	UserID            string     `gorm:"column:user_id;size:36;index;not null"`
	APITokenID        string     `gorm:"column:api_token_id;size:36;uniqueIndex:ux_claude_sessions;not null"`
	SessionKey        string     `gorm:"column:session_key;size:128;uniqueIndex:ux_claude_sessions;not null"` // #nosec G117 -- Claude Code 的会话标识是公开 ID，不是机密
	AgentID           string     `gorm:"column:agent_id;size:128;uniqueIndex:ux_claude_sessions;not null;default:''"`
	CWD               string     `gorm:"column:cwd;size:512;not null;default:''"`
	ProjectName       string     `gorm:"column:project_name;size:255;not null;default:''"`
	Model             string     `gorm:"column:model;size:128;not null;default:''"`
	PermissionMode    string     `gorm:"column:permission_mode;size:64;not null;default:''"`
	State             string     `gorm:"column:state;size:16;not null;default:running"`
	LastLocalPromptAt *time.Time `gorm:"column:last_local_prompt_at"`
	LastEventAt       *time.Time `gorm:"column:last_event_at"`
	FollowupUntil     *time.Time `gorm:"column:followup_until"`
	FirstSeenAt       time.Time  `gorm:"column:first_seen_at;not null"`
	EndedAt           *time.Time `gorm:"column:ended_at"`
	CreatedAt         time.Time  `gorm:"column:created_at;not null"`
}

func (s1ClaudeSession) TableName() string { return "claude_sessions" }

// s1Request maps the requests table. Encrypted columns stay []byte
// (BLOB / bytea); the JSON array risk_flags uses the json serializer.
type s1Request struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string     `gorm:"column:kind;size:16;not null"`
	Status          string     `gorm:"column:status;size:16;not null;default:pending;index"`
	HookEvent       string     `gorm:"column:hook_event;size:64;not null"`
	ToolName        string     `gorm:"column:tool_name;size:128;not null;default:''"`
	Summary         string     `gorm:"column:summary;size:200;not null;default:''"`
	Content         []byte     `gorm:"column:content"`
	RiskFlags       []string   `gorm:"column:risk_flags;serializer:json;type:json"`
	GraceUntil      *time.Time `gorm:"column:grace_until"`
	WaitUntil       *time.Time `gorm:"column:wait_until;index"`
	DecidedAt       *time.Time `gorm:"column:decided_at"`
	DecisionType    string     `gorm:"column:decision_type;size:16;not null;default:''"`
	DecisionMessage []byte     `gorm:"column:decision_message"`
	Answers         []byte     `gorm:"column:answers"`
	RespondedAt     *time.Time `gorm:"column:responded_at"`
	ResponseStatus  string     `gorm:"column:response_status;size:16;not null;default:''"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (s1Request) TableName() string { return "requests" }

// s1Notice maps the notices table (turn-finished reminders).
type s1Notice struct {
	ID              string     `gorm:"column:id;size:36;primaryKey"`
	UserID          string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Kind            string     `gorm:"column:kind;size:32;not null;default:turn_finished"`
	Title           string     `gorm:"column:title;size:255;not null"`
	Body            []byte     `gorm:"column:body"`
	ReadAt          *time.Time `gorm:"column:read_at"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (s1Notice) TableName() string { return "notices" }

// s1Instruction maps the instructions table.
type s1Instruction struct {
	ID               string     `gorm:"column:id;size:36;primaryKey"`
	UserID           string     `gorm:"column:user_id;size:36;index;not null"`
	ClaudeSessionID  string     `gorm:"column:claude_session_id;size:36;index;not null"`
	Body             []byte     `gorm:"column:body;not null"`
	BodyLen          int        `gorm:"column:body_len;not null;default:0"`
	Status           string     `gorm:"column:status;size:16;not null;default:queued;index"`
	CreatedVia       string     `gorm:"column:created_via;size:16;not null"`
	ExpiresAt        time.Time  `gorm:"column:expires_at;not null"`
	DeliveredAt      *time.Time `gorm:"column:delivered_at"`
	DeliveredVia     string     `gorm:"column:delivered_via;size:16;not null;default:''"`
	DeliveredEventID string     `gorm:"column:delivered_event_id;size:36;not null;default:''"`
	CreatedAt        time.Time  `gorm:"column:created_at;not null"`
}

func (s1Instruction) TableName() string { return "instructions" }

// s1HookEvent maps the hook_events table (ingress records, metadata only).
type s1HookEvent struct {
	ID              string    `gorm:"column:id;size:36;primaryKey"`
	UserID          string    `gorm:"column:user_id;size:36;index;not null"`
	APITokenID      string    `gorm:"column:api_token_id;size:36;index;not null"`
	ClaudeSessionID string    `gorm:"column:claude_session_id;size:36;not null;default:''"`
	Event           string    `gorm:"column:event;size:64;not null"`
	Outcome         string    `gorm:"column:outcome;size:16;not null;index"`
	HTTPStatus      int       `gorm:"column:http_status;not null;default:0"`
	LatencyMs       int       `gorm:"column:latency_ms;not null;default:0"`
	RequestID       string    `gorm:"column:request_id;size:36;not null;default:''"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
}

func (s1HookEvent) TableName() string { return "hook_events" }

// s1UserEvent maps the user_events table. Its primary key is
// (user_id, seq) — this table intentionally has no id column.
type s1UserEvent struct {
	UserID    string         `gorm:"column:user_id;size:36;primaryKey"`
	Seq       int64          `gorm:"column:seq;primaryKey"`
	Type      string         `gorm:"column:type;size:64;not null"`
	RefID     string         `gorm:"column:ref_id;size:36;not null;default:''"`
	Payload   map[string]any `gorm:"column:payload;serializer:json;type:json"`
	CreatedAt time.Time      `gorm:"column:created_at;not null"`
}

func (s1UserEvent) TableName() string { return "user_events" }

// s1NotificationOutbox maps the notification_outbox table (durable queue).
type s1NotificationOutbox struct {
	ID        string     `gorm:"column:id;size:36;primaryKey"`
	UserID    string     `gorm:"column:user_id;size:36;index;not null"`
	Channel   string     `gorm:"column:channel;size:16;not null"`
	Kind      string     `gorm:"column:kind;size:64;not null"`
	RefType   string     `gorm:"column:ref_type;size:32;not null;default:''"`
	RefID     string     `gorm:"column:ref_id;size:36;not null;default:''"`
	NotBefore time.Time  `gorm:"column:not_before;not null;index"`
	Status    string     `gorm:"column:status;size:16;not null;default:pending;index"`
	Attempts  int        `gorm:"column:attempts;not null;default:0"`
	LastError string     `gorm:"column:last_error;size:1000;not null;default:''"`
	SentAt    *time.Time `gorm:"column:sent_at"`
	CreatedAt time.Time  `gorm:"column:created_at;not null"`
}

func (s1NotificationOutbox) TableName() string { return "notification_outbox" }

// s1PushSubscription maps the push_subscriptions table.
type s1PushSubscription struct {
	ID            string     `gorm:"column:id;size:36;primaryKey"`
	UserID        string     `gorm:"column:user_id;size:36;index;not null"`
	Endpoint      string     `gorm:"column:endpoint;uniqueIndex;not null"`
	P256DH        string     `gorm:"column:p256dh;not null"`
	Auth          string     `gorm:"column:auth;not null"`
	LastSuccessAt *time.Time `gorm:"column:last_success_at"`
	DisabledAt    *time.Time `gorm:"column:disabled_at"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null"`
}

func (s1PushSubscription) TableName() string { return "push_subscriptions" }

// s1UserSetting maps the user_settings table; user_id is the primary key.
type s1UserSetting struct {
	UserID              string    `gorm:"column:user_id;size:36;primaryKey"`
	NotifyEmail         bool      `gorm:"column:notify_email;not null;default:false"`
	NotifyPush          bool      `gorm:"column:notify_push;not null;default:false"`
	GraceSeconds        int       `gorm:"column:grace_seconds;not null;default:15"`
	WaitSeconds         int       `gorm:"column:wait_seconds;not null;default:300"`
	PresenceSeconds     int       `gorm:"column:presence_seconds;not null;default:300"`
	FollowupSeconds     int       `gorm:"column:followup_seconds;not null;default:60"`
	DenyOnTimeout       bool      `gorm:"column:deny_on_timeout;not null;default:false"`
	DenyMessage         string    `gorm:"column:deny_message;size:500;not null;default:''"`
	InstructionTTLHours int       `gorm:"column:instruction_ttl_hours;not null;default:72"`
	Locale              string    `gorm:"column:locale;size:16;not null;default:zh-CN"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
	CreatedAt           time.Time `gorm:"column:created_at;not null"`
}

func (s1UserSetting) TableName() string { return "user_settings" }

// s1AuditLog maps the audit_log table. UserID is the acting user and
// is empty for system actions.
type s1AuditLog struct {
	ID         string         `gorm:"column:id;size:36;primaryKey"`
	UserID     string         `gorm:"column:user_id;size:36;index;not null;default:''"`
	IP         string         `gorm:"column:ip;size:64;not null;default:''"`
	Action     string         `gorm:"column:action;size:64;not null;index"`
	TargetType string         `gorm:"column:target_type;size:32;not null;default:''"`
	TargetID   string         `gorm:"column:target_id;size:36;not null;default:''"`
	Meta       map[string]any `gorm:"column:meta;serializer:json;type:json"`
	CreatedAt  time.Time      `gorm:"column:created_at;not null;index"`
}

func (s1AuditLog) TableName() string { return "audit_log" }

// s1SystemSetting maps the system_settings table (key-value, JSON values).
type s1SystemSetting struct {
	Key       string         `gorm:"column:key;size:64;primaryKey"`
	Value     map[string]any `gorm:"column:value;serializer:json;type:json;not null"`
	UpdatedAt time.Time      `gorm:"column:updated_at;not null"`
	UpdatedBy string         `gorm:"column:updated_by;size:36;not null;default:''"`
	CreatedAt time.Time      `gorm:"column:created_at;not null"`
}

func (s1SystemSetting) TableName() string { return "system_settings" }
