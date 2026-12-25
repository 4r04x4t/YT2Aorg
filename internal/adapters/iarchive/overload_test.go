package iarchive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// spamAnswer is a refusal as uploaders report it from archive.org: the code
// and the message are those of an overload, and only the resource tells.
func spamAnswer(w http.ResponseWriter) {
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `<?xml version='1.0' encoding='UTF-8'?><Error><Code>SlowDown</Code>`+
		`<Message>Please reduce your request rate.</Message>`+
		`<Resource>Your upload of test-item from username someone@example.com appears to be spam. `+
		`If you believe this is a mistake, contact info@archive.org and include this entire message in your email.</Resource>`+
		`<RequestId>5b3fc8e7-bbcd-4049-bc51-d5502f71f821</RequestId></Error>`)
}

// limitServer answers the load check of IA-S3 in front of a fake archive.
type limitServer struct {
	*fakeIA
	answer func(w http.ResponseWriter, check int)

	checkMu sync.Mutex
	queries []url.Values
}

func (s *limitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !r.URL.Query().Has("check_limit") {
		s.fakeIA.ServeHTTP(w, r)
		return
	}
	s.checkMu.Lock()
	s.queries = append(s.queries, r.URL.Query())
	check := len(s.queries)
	s.checkMu.Unlock()
	s.answer(w, check)
}

func overLimit(value string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) {
		fmt.Fprintf(w, `{"bucket":"b","over_limit":%s,"detail":{}}`, value)
	}
}

// TestSpamVerdictEndsTheUploadAtOnce: asking again cannot help, and every
// further try may make the archive trust the account less.
func TestSpamVerdictEndsTheUploadAtOnce(t *testing.T) {
	for _, tt := range []struct {
		name, refused string
		policy        RetryPolicy
		nothing       bool
	}{
		{"first file", "a.webm", patient(time.Hour), true},
		{"later file", "a.info.json", patient(time.Hour), false},
		{"without patience", "a.webm", RetryPolicy{MaxAttempts: 4, BaseDelay: time.Second, MaxDelay: time.Second}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video", "a.info.json": "{}"}, "a.webm", "a.info.json")
			fake := newFakeIA(t)
			refuseFile(fake, tt.refused, forever, spamAnswer)
			c, rec := newTestClient(t, &limitServer{fakeIA: fake, answer: overLimit("1")}, WithRetry(tt.policy))
			err := c.Upload(t.Context(), item)
			if !errors.Is(err, domain.ErrArchiveSpam) || !errors.Is(err, domain.ErrArchiveRefused) || errors.Is(err, domain.ErrArchiveBusy) {
				t.Fatalf("err = %v, want domain.ErrArchiveSpam and not ErrArchiveBusy", err)
			}
			if errors.Is(err, domain.ErrNothingUploaded) != tt.nothing {
				t.Errorf("err = %v, want ErrNothingUploaded: %t", err, tt.nothing)
			}
			if sent := sentPuts(fake, item, tt.refused); sent != 1 || len(rec.all()) != 0 {
				t.Errorf("sent the file %d times with waits %v, want one try", sent, rec.all())
			}
			for _, part := range []string{"appears to be spam", "contact info@archive.org", "5b3fc8e7-bbcd-4049-bc51-d5502f71f821"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q lacks %q, which the owner has to send to the archive", err, part)
				}
			}
			if strings.Contains(err.Error(), "someone") || strings.Contains(err.Error(), "example.com") {
				t.Errorf("error %q names the owner's account", err)
			}
		})
	}
}

// TestSpamVerdictWithoutXMLOrWithOtherStatus: the words decide, not the form.
func TestSpamVerdictWithoutXMLOrWithOtherStatus(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"plain text": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "Your upload Appears To Be Spam")
		},
		"forbidden": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Resource>this appears to be spam</Resource></Error>`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
			fake := newFakeIA(t)
			refuseFile(fake, ".webm", forever, answer)
			c, _ := newTestClient(t, fake, WithRetry(patient(time.Hour)))
			err := c.Upload(t.Context(), item)
			if !errors.Is(err, domain.ErrArchiveSpam) || sentPuts(fake, item, "a.webm") != 1 {
				t.Errorf("err = %v after %d tries, want domain.ErrArchiveSpam after one", err, sentPuts(fake, item, "a.webm"))
			}
		})
	}
}

// TestOnlyARealOverloadIsWaitedOut: the archive's own load check tells whether
// a refusal without a reason is an overload.
func TestOnlyARealOverloadIsWaitedOut(t *testing.T) {
	status := func(code int) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) { w.WriteHeader(code) }
	}
	for _, tt := range []struct {
		name  string
		limit func(http.ResponseWriter, int)
		want  error // nil: waited out until the archive took the file
	}{
		{"over the limit", overLimit("1"), nil},
		{"the check is broken", status(http.StatusInternalServerError), nil},
		{"the check is refused", status(http.StatusServiceUnavailable), nil},
		{"the check says nothing", func(w http.ResponseWriter, _ int) { fmt.Fprint(w, `{"error":"try later"}`) }, nil},
		{"the check is no JSON", func(w http.ResponseWriter, _ int) { fmt.Fprint(w, `<html>`) }, nil},
		{"room for more", overLimit("0"), domain.ErrArchiveRefused},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const refusals = 20
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
			fake := newFakeIA(t)
			refuseFile(fake, ".webm", refusals, slowDown)
			c, rec := newTestClient(t, &limitServer{fakeIA: fake, answer: tt.limit}, WithRetry(patient(time.Hour)))
			err := c.Upload(t.Context(), item)
			if tt.want == nil {
				if err != nil || len(rec.all()) != refusals {
					t.Fatalf("err = %v after waits %v, want the overload waited out", err, rec.all())
				}
				return
			}
			if !errors.Is(err, tt.want) || errors.Is(err, domain.ErrArchiveSpam) || errors.Is(err, domain.ErrArchiveBusy) {
				t.Fatalf("err = %v, want only %v", err, tt.want)
			}
			if !errors.Is(err, domain.ErrNothingUploaded) || sentPuts(fake, item, "a.webm") != 3 {
				t.Errorf("err = %v after %d tries, want nothing uploaded after MaxAttempts = 3", err, sentPuts(fake, item, "a.webm"))
			}
		})
	}
}

// TestOverloadBetweenRefusalsStartsTheCountAgain: an overload explains the
// refusal, so the ones without an explanation are no longer in a row.
func TestOverloadBetweenRefusalsStartsTheCountAgain(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", 5, slowDown)
	server := &limitServer{fakeIA: fake, answer: func(w http.ResponseWriter, check int) {
		over := "0"
		if check == 3 {
			over = "1"
		}
		overLimit(over)(w, check)
	}}
	c, _ := newTestClient(t, server, WithRetry(patient(time.Hour)))
	if err := c.Upload(t.Context(), item); err != nil {
		t.Errorf("err = %v, want the file stored: two refusals, an overload, two refusals", err)
	}
}

// TestLoadCheckNamesTheItemAndHidesTheKey: the archive wants the access key in
// the address of the check, so no error may quote that address.
func TestLoadCheckNamesTheItemAndHidesTheKey(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, slowDown)
	server := &limitServer{fakeIA: fake, answer: overLimit("0")}
	c, _ := newTestClient(t, server, WithRetry(patient(time.Hour)))
	err := c.Upload(t.Context(), item)
	assertNoSecret(t, fmt.Sprint(err))
	if len(server.queries) == 0 {
		t.Fatal("the load check was never asked")
	}
	for _, q := range server.queries {
		if q.Get("bucket") != item.Identifier || q.Get("accesskey") != testAccess || strings.Contains(q.Encode(), testSecret) {
			t.Errorf("load check asked for bucket %q and key set %t", q.Get("bucket"), q.Has("accesskey"))
		}
	}
	down, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	_, err = down.overLimit(t.Context(), item.Identifier)
	if err == nil {
		t.Fatal("a broken check must not count as an answer")
	}
	assertNoSecret(t, err.Error())
}

// TestCancelledLoadCheckEndsTheUpload: stopping the server must not wait.
func TestCancelledLoadCheckEndsTheUpload(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, slowDown)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	server := &limitServer{fakeIA: fake, answer: func(http.ResponseWriter, int) {
		cancel()
		<-release // the check itself never answers in time
	}}
	c, _ := newTestClient(t, server, WithRetry(patient(time.Hour)))
	ended := make(chan error, 1)
	go func() { ended <- c.Upload(ctx, item) }()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) || errors.Is(err, domain.ErrArchiveBusy) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the upload still waits for the load check after it was cancelled")
	}
	close(release)
}

// TestTooManyRequestsIsAlwaysWaitedOut: a 429 says by itself what it means.
func TestTooManyRequestsIsAlwaysWaitedOut(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", 10, status(http.StatusTooManyRequests))
	server := &limitServer{fakeIA: fake, answer: overLimit("0")}
	c, _ := newTestClient(t, server, WithRetry(patient(time.Hour)))
	if err := c.Upload(t.Context(), item); err != nil || len(server.queries) != 0 {
		t.Errorf("err = %v after %d load checks, want the file stored without one", err, len(server.queries))
	}
}

// TestLoadCheckIsNotRedirected: a followed redirect would hand the access key
// in the address to another host, as the referrer.
func TestLoadCheckIsNotRedirected(t *testing.T) {
	asked := 0
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		overLimit("0")(w, 1)
	}))
	defer other.Close()
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/moved", http.StatusFound)
	}))
	if _, err := c.overLimit(t.Context(), "item"); err == nil || asked != 0 {
		t.Errorf("err = %v after %d requests to the other host, want no answer and none", err, asked)
	}
}

// TestRefusalDoesNotSleepForDays: only an overload is waited out for long.
func TestRefusalDoesNotSleepForDays(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, retryAfter(http.StatusServiceUnavailable, "2592000"))
	policy := patient(time.Hour)
	c, rec := newTestClient(t, &limitServer{fakeIA: fake, answer: overLimit("0")}, WithRetry(policy))
	if err := c.Upload(t.Context(), item); !errors.Is(err, domain.ErrArchiveRefused) {
		t.Fatalf("err = %v, want domain.ErrArchiveRefused", err)
	}
	for _, wait := range rec.all() {
		if wait > policy.BusyMaxDelay {
			t.Errorf("waited %v, want at most %v", wait, policy.BusyMaxDelay)
		}
	}
}

// TestMessageHidesTheAccountToo: the archive may name the uploader anywhere.
func TestMessageHidesTheAccountToo(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	refuseFile(fake, ".webm", forever, s3Error(http.StatusServiceUnavailable, "SlowDown",
		"Your upload of x from username John Doe appears to be spam, me@example.com"))
	c, _ := newTestClient(t, fake, WithRetry(patient(time.Hour)))
	err := c.Upload(t.Context(), item)
	if !errors.Is(err, domain.ErrArchiveSpam) || !strings.Contains(err.Error(), "from username [hidden] appears to be spam, [hidden]") {
		t.Errorf("err = %v, want the spam verdict without the account", err)
	}
}

func TestReasonHidesAccountsAndIsShort(t *testing.T) {
	c, _ := newTestClient(t, newFakeIA(t))
	for _, tt := range []struct{ name, resource, want string }{
		{"empty", " ", ""},
		{"request to sign", "PUT 'PUT\n\nx-amz' did not match", ""},
		{"mail address", "from username a.b+c@mail.example.org appears", "from username [hidden] appears"},
		{"account name", "from username Some_One appears", "from username [hidden] appears"},
		{"name of two words", "from username Some One appears to be spam", "from username [hidden] appears to be spam"},
		{"other address", "write to me@example.org or info@archive.org.", "write to [hidden] or info@archive.org."},
		{"look-alike address", "write to x@archive.org.example.com", "write to [hidden]"},
		{"keys and lines", "a\n  " + testAccess + "\tb", "a " + redacted + " b"},
		{"long", strings.Repeat("é", 600), strings.Repeat("é", maxReason) + "…"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := c.reason(tt.resource); got != tt.want {
				t.Errorf("reason = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestAnOutageIsNotARefusal: a refusal stops the job for a person, so it must
// not be read into an outage in which one of the answers was a 503.
func TestAnOutageIsNotARefusal(t *testing.T) {
	broken := status(http.StatusBadGateway)
	type answers = []func(http.ResponseWriter)
	for _, tt := range []struct {
		name    string
		answers answers
		refused bool
	}{
		{"every answer refuses", answers{slowDown}, true},
		{"a refusal after errors", answers{broken, broken, slowDown}, false},
		{"errors after a refusal", answers{slowDown, broken, broken}, false},
		// A connection that breaks while the archive refuses is no outage.
		{"refusals after an error", answers{broken, slowDown, slowDown}, true},
		{"an error after refusals", answers{slowDown, slowDown, broken}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
			fake := newFakeIA(t)
			answerPuts(fake, tt.answers)
			c, _ := newTestClient(t, &limitServer{fakeIA: fake, answer: overLimit("0")}, WithRetry(patient(time.Hour)))
			err := c.Upload(t.Context(), item)
			if sent := sentPuts(fake, item, "a.webm"); err == nil || sent != 3 {
				t.Fatalf("err = %v after %d tries, want a failure after 3", err, sent)
			}
			if errors.Is(err, domain.ErrArchiveRefused) != tt.refused {
				t.Errorf("err = %v, want ErrArchiveRefused: %t", err, tt.refused)
			}
		})
	}
}

// TestAnOverloadEndsAnOutage: what failed before the archive was busy says
// nothing about the refusals after it.
func TestAnOverloadEndsAnOutage(t *testing.T) {
	item := testItem(t, map[string]string{"a.webm": "video"}, "a.webm")
	fake := newFakeIA(t)
	broken := status(http.StatusBadGateway)
	answerPuts(fake, []func(http.ResponseWriter){broken, broken, slowDown})
	server := &limitServer{fakeIA: fake, answer: func(w http.ResponseWriter, check int) {
		overLimit(map[bool]string{true: "1", false: "0"}[check == 1])(w, check)
	}}
	c, _ := newTestClient(t, server, WithRetry(patient(time.Hour)))
	if err := c.Upload(t.Context(), item); !errors.Is(err, domain.ErrArchiveRefused) {
		t.Errorf("err = %v, want domain.ErrArchiveRefused: two errors, an overload, three refusals", err)
	}
}

// A look-up that gives up in front of a busy archive says so, so that the job
// waits without using up an attempt. A verify timeout must not: it would send
// the upload again each time.
func TestBusyLookUps(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		fake := newFakeIA(t)
		fake.metadataHook = func(w http.ResponseWriter, _ string, _ int) bool {
			if status == http.StatusServiceUnavailable {
				slowDown(w)
			} else {
				w.WriteHeader(status)
			}
			return true
		}
		c, _ := newTestClient(t, fake, WithIdentifier(func(domain.Info) string { return "item" }),
			WithVerifyPolling(time.Second, 3*time.Second))
		if _, _, err := c.Find(t.Context(), domain.Info{ID: "x", Extractor: "youtube"}); !errors.Is(err, domain.ErrArchiveBusy) {
			t.Errorf("Find at HTTP %d: %v; want domain.ErrArchiveBusy", status, err)
		}
		err := c.Verify(t.Context(), testItem(t, map[string]string{"a.webm": "video"}, "a.webm"))
		if !errors.Is(err, ErrNotVerified) || errors.Is(err, domain.ErrArchiveBusy) {
			t.Errorf("Verify at HTTP %d: %v; want only ErrNotVerified", status, err)
		}
	}
}
