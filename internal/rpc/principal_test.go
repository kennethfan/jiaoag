package rpc

import "testing"

func TestPrincipalAdminDetection(t *testing.T) {
	if !Owner().IsAdmin() {
		t.Fatal("进程内 owner 应视为管理员")
	}
	if Owner().User != "" {
		t.Fatalf("owner 不该有显示名，实际 %q", Owner().User)
	}
	cases := []struct {
		name string
		p    Principal
		want bool
	}{
		{"admin", Principal{User: "bob", Role: "admin"}, true},
		{"member", Principal{User: "alice", Role: "member"}, false},
		{"viewer", Principal{User: "ci", Role: "viewer"}, false},
		{"无角色旧令牌", Principal{TokenName: "old"}, false},
		{"审批票据", TicketPrincipal("apr_1", "ses_1"), false},
	}
	for _, tc := range cases {
		if got := tc.p.IsAdmin(); got != tc.want {
			t.Fatalf("%s: IsAdmin=%v，期望 %v", tc.name, got, tc.want)
		}
	}
}
