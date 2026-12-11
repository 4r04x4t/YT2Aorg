package access

import (
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ValidateProxyURL accepts credential-bearing HTTP, HTTPS, and SOCKS5 URLs.
func ValidateProxyURL(raw string) error {
	return domain.ValidateProxyURL(raw)
}

// MaskProxyURL hides all user information and never returns malformed input.
func MaskProxyURL(raw string) string {
	return domain.MaskProxyURL(raw)
}
