package app

import (
	"errors"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestStoredSessionPolicyTakesPrecedenceOverMachineCookiePath(t *testing.T) {
	tests := []struct {
		name string
		info domain.Info
		opts Options
		want error
	}{
		{
			name: "unverified stored session",
			info: domain.Info{AgeLimit: 18},
			opts: Options{Fetch: domain.FetchOptions{CookiesFile: "machine.txt", CookieData: []byte("cookies")}},
			want: domain.ErrAgeRestricted,
		},
		{
			name: "nonmember stored session",
			info: domain.Info{Availability: "subscriber_only"},
			opts: Options{IncludeMembersOnly: true, Fetch: domain.FetchOptions{
				CookiesFile: "machine.txt", CookieData: []byte("cookies"),
			}},
			want: domain.ErrMembersOnly,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkPolicy(tt.info, tt.opts); !errors.Is(err, tt.want) {
				t.Fatalf("checkPolicy error = %v, want %v", err, tt.want)
			}
		})
	}
}
