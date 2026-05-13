package circuit

import (
	"testing"

	"model-test-platform/server/internal/domain"
)

func TestAffectedScopesForBreakerErrorClasses(t *testing.T) {
	tests := []struct {
		name       string
		scope      string
		errorClass domain.ErrorClass
		want       []scopedID
	}{
		{
			name:       "provider model upstream failure",
			scope:      ScopeProviderModel,
			errorClass: domain.ErrorUpstream5xx,
			want:       []scopedID{{scope: ScopeProviderModel, id: 10}},
		},
		{
			name:       "key model rate limit failure",
			scope:      ScopeKeyModel,
			errorClass: domain.ErrorRateLimit,
			want:       []scopedID{{scope: ScopeKeyModel, id: 10}},
		},
		{
			name:       "provider upstream failure ignores broad provider scope",
			scope:      ScopeProvider,
			errorClass: domain.ErrorUpstream5xx,
			want:       nil,
		},
		{
			name:       "config auth only affects key",
			scope:      ScopeKey,
			errorClass: domain.ErrorConfigAuth,
			want:       []scopedID{{scope: ScopeKey, id: 10}},
		},
		{
			name:       "config auth ignores provider scope",
			scope:      ScopeProvider,
			errorClass: domain.ErrorConfigAuth,
			want:       nil,
		},
		{
			name:       "validation ignored",
			scope:      ScopeProvider,
			errorClass: domain.ErrorValidation,
			want:       nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := affectedScopes(tt.scope, 10, tt.errorClass)
			if len(got) != len(tt.want) {
				t.Fatalf("len(got) = %d, want %d: %#v", len(got), len(tt.want), got)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got[%d] = %#v, want %#v", i, got[i], tt.want[i])
				}
			}
		})
	}
}
