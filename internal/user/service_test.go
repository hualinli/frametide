package user

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeUsername(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
	}{
		{"帧", "帧"},
		{"\t 帧潮_A9\u3000", "帧潮_A9"},
		{"Cafe\u0301", "Café"},
		{strings.Repeat("e\u0301", 32), strings.Repeat("é", 32)},
	} {
		got, err := normalizeUsername(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("normalizeUsername(%q) = %q, %v, want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"", " \t\u3000", "帧 潮", "foo-bar", "a@b", "🌊", strings.Repeat("帧", 33)} {
		if _, err := normalizeUsername(raw); !errors.Is(err, ErrInvalidUsername) {
			t.Errorf("normalizeUsername(%q) error = %v, want ErrInvalidUsername", raw, err)
		}
	}
}

func TestRegisterRejectsInvalidPasswordBeforeStorage(t *testing.T) {
	// Invalid input must fail before hashing, generating an ID or accessing the repository.
	s := &Service{}
	for _, password := range []string{"", strings.Repeat("字", 7), strings.Repeat(" ", 8), strings.Repeat("字", 129)} {
		if _, err := s.Register(t.Context(), "帧潮", password); !errors.Is(err, ErrInvalidPassword) {
			t.Errorf("password length %d: got %v, want ErrInvalidPassword", len([]rune(password)), err)
		}
	}
}
