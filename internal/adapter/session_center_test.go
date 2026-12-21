package adapter

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestSessionRouteClassification(t *testing.T) {
	previous := continueSession.Load()
	continueSession.Store(true)
	defer continueSession.Store(previous)

	base := context.Background()
	cases := []struct {
		name       string
		ctx        context.Context
		sessionKey string
		hasTools   bool
		wantMode   string
		wantBasis  []string
	}{
		{
			name: "单轮无状态 API", ctx: withAutoSession(base, "", false, false, false),
			wantMode: "stateless", wantBasis: []string{"single_turn"},
		},
		{
			name: "显式会话", ctx: withAutoSession(base, "conv_1", false, false, false), sessionKey: "conv_1",
			wantMode: "sticky", wantBasis: []string{"session"},
		},
		{
			name: "多轮历史", ctx: withAutoSession(base, "", true, false, false),
			wantMode: "sticky", wantBasis: []string{"history"},
		},
		{
			name: "工具定义", ctx: withAutoSession(base, "", false, true, false),
			wantMode: "sticky", wantBasis: []string{"tools"},
		},
		{
			name: "显式思考", ctx: withAutoSession(base, "", false, false, true),
			wantMode: "sticky", wantBasis: []string{"thinking"},
		},
		{
			name: "账号亲和", ctx: withStickyAffinity(withAutoSession(base, "", false, false, false)),
			wantMode: "affinity", wantBasis: []string{"affinity"},
		},
	}
	for _, tc := range cases {
		mode, basis := sessionRouteClassification(tc.ctx, tc.sessionKey, tc.hasTools)
		if mode != tc.wantMode {
			t.Fatalf("%s: 期望模式 %q，实际 %q", tc.name, tc.wantMode, mode)
		}
		tokens := strings.Split(basis, ",")
		for _, want := range tc.wantBasis {
			if !slices.Contains(tokens, want) {
				t.Fatalf("%s: 判定依据 %q 缺少 %q", tc.name, basis, want)
			}
		}
	}
}

func TestSessionRouteClassificationWhenContinueDisabled(t *testing.T) {
	previous := continueSession.Load()
	continueSession.Store(false)
	defer continueSession.Store(previous)

	ctx := withAutoSession(context.Background(), "", false, false, false)
	mode, basis := sessionRouteClassification(ctx, "", false)
	if mode != "stateless" {
		t.Fatalf("关闭续接后应走无状态路由，实际 %q", mode)
	}
	if !slices.Contains(strings.Split(basis, ","), "continue_disabled") {
		t.Fatalf("判定依据应说明续接已关闭，实际 %q", basis)
	}
	if !slices.Contains(strings.Split(basis, ","), "single_turn") {
		t.Fatalf("关闭续接后单轮请求仍应标记 single_turn，实际 %q", basis)
	}
}
