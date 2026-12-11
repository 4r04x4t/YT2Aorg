// Package access validates and selects private proxy and cookie access data.
package access

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const maxCookieLine = 1 << 20

// NetscapeCookies is a validated cookie file with expired entries removed.
type NetscapeCookies struct {
	Cookies   []byte
	ExpiresAt time.Time
}

// ParseNetscapeCookies validates a Netscape cookie file without including
// cookie contents in errors. Expired entries are omitted.
func ParseNetscapeCookies(data []byte, now time.Time) (NetscapeCookies, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), maxCookieLine)
	var lines []string
	var expiresAt time.Time
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" || (strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#HttpOnly_")) {
			continue
		}
		expiry, err := validateCookieLine(line, lineNumber)
		if err != nil {
			return NetscapeCookies{}, err
		}
		if expiry > 0 {
			expires := time.Unix(expiry, 0).UTC()
			if !expires.After(now) {
				continue
			}
			if expiresAt.IsZero() || expires.Before(expiresAt) {
				expiresAt = expires
			}
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return NetscapeCookies{}, errors.New("read cookie file: line exceeds the 1 MiB limit")
	}
	if len(lines) == 0 {
		return NetscapeCookies{}, errors.New("cookie file contains no unexpired cookies")
	}
	var result strings.Builder
	result.WriteString("# Netscape HTTP Cookie File\n")
	for _, line := range lines {
		result.WriteString(line)
		result.WriteByte('\n')
	}
	return NetscapeCookies{Cookies: []byte(result.String()), ExpiresAt: expiresAt}, nil
}

func validateCookieLine(line string, lineNumber int) (int64, error) {
	fields := strings.Split(line, "\t")
	if len(fields) != 7 {
		return 0, cookieLineError(lineNumber, "expected seven tab-separated fields")
	}
	domain := fields[0]
	if strings.HasPrefix(line, "#HttpOnly_") {
		domain = strings.TrimPrefix(domain, "#HttpOnly_")
	}
	if domain == "" || strings.ContainsAny(domain, " \t\r\n") {
		return 0, cookieLineError(lineNumber, "invalid domain")
	}
	if !validCookieFlag(fields[1]) || !validCookieFlag(fields[3]) {
		return 0, cookieLineError(lineNumber, "invalid cookie flag")
	}
	if fields[2] == "" || fields[2][0] != '/' || fields[5] == "" {
		return 0, cookieLineError(lineNumber, "invalid cookie path or name")
	}
	expiry, err := strconv.ParseInt(fields[4], 10, 64)
	if err != nil || expiry < 0 {
		return 0, cookieLineError(lineNumber, "invalid expiration time")
	}
	return expiry, nil
}

func validCookieFlag(value string) bool {
	return strings.EqualFold(value, "TRUE") || strings.EqualFold(value, "FALSE")
}

func cookieLineError(line int, reason string) error {
	return fmt.Errorf("parse cookie file line %d: %s", line, reason)
}
