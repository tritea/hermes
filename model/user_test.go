package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeEmail_TrimsAndLowercases(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"already lower", "u@example.com", "u@example.com"},
		{"upper case", "U@Example.COM", "u@example.com"},
		{"surrounding spaces", "  u@example.com \t", "u@example.com"},
		{"inner stays", "u.name+x@example.com", "u.name+x@example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, NormalizeEmail(tc.in))
		})
	}
}

func TestValidateEmail_ReportsStructuralProblems(t *testing.T) {
	cases := []struct {
		name  string
		email string
		want  []FieldIssue
	}{
		{"empty", "", []FieldIssue{{Field: "email", Rule: "required"}}},
		{"too long", strings.Repeat("a", 260), []FieldIssue{
			{Field: "email", Rule: "max"},
			{Field: "email", Rule: "email"},
		}},
		{"no at", "userexample.com", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"two at", "a@@b.c", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"empty local", "@b.c", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"empty domain", "a@", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"space inside", "a b@c.d", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"domain no dot", "a@localhost", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"domain leading dot", "a@.b.c", []FieldIssue{{Field: "email", Rule: "email"}}},
		{"valid", "u.name+x@example.co", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ValidateEmail(tc.email))
		})
	}
}

func TestValidatePassword_EnforcesLengthAndEmailRule(t *testing.T) {
	cases := []struct {
		name     string
		password string
		email    string
		want     []FieldIssue
	}{
		{"too short", "a1b2c3d", "u@example.com", []FieldIssue{{Field: "password", Rule: "min"}}},
		{"exactly 8", "a1b2c3d4", "u@example.com", nil},
		{"129 chars", strings.Repeat("x", 129), "u@example.com", []FieldIssue{{Field: "password", Rule: "max"}}},
		{"same as email", "u@example.com", "u@example.com", []FieldIssue{{Field: "password", Rule: "ne_email"}}},
		{"same as email upper", "U@EXAMPLE.COM", "u@example.com", []FieldIssue{{Field: "password", Rule: "ne_email"}}},
		{"valid long", "correct horse battery staple 123", "u@example.com", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ValidatePassword(tc.password, tc.email))
		})
	}
}

func TestValidatePassword_CountsRunesNotBytes(t *testing.T) {
	// 8 个多字节字符：按字符数合法，按字节数会超 8。
	password := "密码密码密码密码"
	assert.Len(t, []rune(password), 8)
	assert.Empty(t, ValidatePassword(password, "u@example.com"))

	// 129 个字符：超上限。
	assert.NotEmpty(t, ValidatePassword(string(make([]rune, 129))+"", "u@example.com"))
}

func TestSameEmail_IgnoresCaseAndPadding(t *testing.T) {
	assert.True(t, SameEmail("  U@Example.com ", "u@example.com"))
	assert.False(t, SameEmail("u@other.com", "u@example.com"))
}

func TestUserStatusAndRole_Vocabulary(t *testing.T) {
	assert.True(t, IsValidUserStatus(UserStatusPending))
	assert.True(t, IsValidUserStatus(UserStatusActive))
	assert.True(t, IsValidUserStatus(UserStatusDisabled))
	assert.False(t, IsValidUserStatus("deleted"))
	assert.True(t, IsValidUserRole(UserRoleUser))
	assert.True(t, IsValidUserRole(UserRoleAdmin))
	assert.False(t, IsValidUserRole("owner"))
}

func TestUser_IsActivateable(t *testing.T) {
	verified := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	assert.True(t, User{Status: UserStatusPending}.IsActivateable())
	assert.False(t, User{Status: UserStatusActive, EmailVerifiedAt: &verified}.IsActivateable())
	assert.False(t, User{Status: UserStatusDisabled}.IsActivateable())
}

func TestUser_String_HidesSecrets(t *testing.T) {
	u := User{ID: "u1", Email: "u@example.com", Role: UserRoleUser, Status: UserStatusActive, PasswordHash: "$argon2id$secret"}
	s := u.String()
	assert.Contains(t, s, "u@example.com")
	assert.NotContains(t, s, "argon2id", "调试串不得包含口令散列")
}
