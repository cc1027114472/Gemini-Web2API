package gemini

import (
	"errors"
	"fmt"
	"testing"
)

// TestIsForbiddenError 验证无权限判定覆盖账号受限与 HTTP 403，并排除认证错误、IP 限制与不支持模型
func TestIsForbiddenError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"restricted", fmt.Errorf("wrapped: %w", ErrAccountRestricted), true},
		{"forbidden403", &ProtocolError{HTTPStatus: 403, Code: 403}, true},
		{"forbidden403CauseSignedOut", &ProtocolError{HTTPStatus: 403, Code: 403, Cause: ErrSignedOut}, true},
		{"ipRestricted403", &ProtocolError{HTTPStatus: 403, Code: 1060}, false},
		{"unsupported403", &ProtocolError{HTTPStatus: 403, Code: 1061}, false},
		{"unauthorized", &ProtocolError{HTTPStatus: 401, Code: 401}, false},
		{"signedOut", ErrSignedOut, false},
		{"transport", errors.New("boom"), false},
	}
	for _, tc := range cases {
		if got := IsForbiddenError(tc.err); got != tc.want {
			t.Errorf("%s: IsForbiddenError = %v, want %v", tc.name, got, tc.want)
		}
	}
}
