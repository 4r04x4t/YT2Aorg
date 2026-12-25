package iarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// scriptedTransport answers every upload attempt as its script says, after
// reading a set number of bytes of the file. The last step repeats.
type scriptedTransport struct {
	steps []scriptStep
	calls int
}

type scriptStep struct {
	// read is how many bytes of the body are read before the answer; -1
	// reads all of it.
	read int64
	// status is the answer; 0 breaks the connection instead.
	status int
}

func (s *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet { // the load check: the refusals are an overload
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(`{"over_limit":1}`)), Request: req,
		}, nil
	}
	step := s.steps[min(s.calls, len(s.steps)-1)]
	s.calls++
	var err error
	if step.read < 0 {
		_, err = io.Copy(io.Discard, req.Body)
	} else {
		_, err = io.CopyN(io.Discard, req.Body, step.read)
	}
	_ = req.Body.Close()
	switch {
	case err != nil:
		return nil, err
	case step.status == 0:
		return nil, errors.New("connection reset by peer")
	}
	body := ""
	if step.status == http.StatusServiceUnavailable {
		body = `<Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`
	}
	return &http.Response{
		StatusCode: step.status, Header: http.Header{}, Request: req,
		Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}

// TestRetryChargeAfterBusyAnswerCountsBytesRead checks what a retry costs the
// data cap. The whole file was charged before the first try. A busy archive
// that read only part of it leaves the rest of that charge unused, so the
// retry is charged the part that was read; after any other failure it is
// charged the whole file again.
func TestRetryChargeAfterBusyAnswerCountsBytesRead(t *testing.T) {
	const file = "0123456789"
	busyAfter := func(n int64) scriptStep { return scriptStep{read: n, status: http.StatusServiceUnavailable} }
	stored := scriptStep{read: -1, status: http.StatusOK}
	type script = []scriptStep
	for _, tt := range []struct {
		name  string
		file  string
		steps script
		want  []int64
	}{
		{"busy after part of the file", file, script{busyAfter(4), stored}, []int64{4}},
		{"busy before the file was read", file, script{busyAfter(0), stored}, []int64{0}},
		{"busy after the whole file", file, script{busyAfter(10), stored}, []int64{10}},
		{"busy with an empty file", "", script{busyAfter(0), stored}, []int64{0}},
		{"429 after part of the file", file, script{{read: 4, status: http.StatusTooManyRequests}, stored}, []int64{4}},
		{"every busy try is charged what it read", file, script{busyAfter(4), busyAfter(0), busyAfter(7), stored}, []int64{4, 0, 7}},
		{"internal error after part of the file", file, script{{read: 4, status: http.StatusInternalServerError}, stored}, []int64{10}},
		{"broken connection after part of the file", file, script{{read: 4}, stored}, []int64{10}},
		{
			"only the retry after a busy answer is cheaper", file,
			script{busyAfter(4), {read: 2, status: http.StatusBadGateway}, busyAfter(3), stored}, []int64{4, 10, 3},
		},
	} {
		for name, policy := range map[string]RetryPolicy{
			"without patience": {MaxAttempts: 8},
			"with patience":    {MaxAttempts: 8, BusyPatience: time.Hour},
		} {
			t.Run(tt.name+" "+name, func(t *testing.T) {
				item := testItem(t, map[string]string{"a.webm": tt.file}, "a.webm")
				transport := &scriptedTransport{steps: tt.steps}
				c, err := New(Credentials{AccessKey: testAccess, SecretKey: testSecret},
					WithArchiveURL("https://archive.test"), WithS3URL("https://s3.test"),
					WithHTTPClient(&http.Client{Transport: transport}),
					WithSleep((&recorder{}).sleep), WithRetry(policy))
				if err != nil {
					t.Fatal(err)
				}
				var charges []int64
				err = c.UploadWithRetryCharge(t.Context(), item, func(_ context.Context, n int64) error {
					charges = append(charges, n)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if fmt.Sprint(charges) != fmt.Sprint(tt.want) || transport.calls != len(tt.steps) {
					t.Errorf("charges = %v in %d tries, want %v in %d", charges, transport.calls, tt.want, len(tt.steps))
				}
			})
		}
	}
}
