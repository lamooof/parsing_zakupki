package parser

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

var errRateLimited = errors.New("HTTP 429")

func RetryableDownload(err error) bool {
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.Canceled) || errors.Is(err, errRateLimited)
}

// All workers share one request budget. A 429 pauses attachment requests
// only. The SOAP feed and already cached documents remain available.
var fileRequests struct {
	sync.Mutex
	next    time.Time
	penalty time.Duration
}

func waitForFile(ctx context.Context) error {
	for {
		fileRequests.Lock()
		wait := time.Until(fileRequests.next)
		if deadline, ok := ctx.Deadline(); ok && fileRequests.penalty > 0 && deadline.Before(fileRequests.next) {
			fileRequests.Unlock()
			return errRateLimited
		}
		if wait <= 0 {
			fileRequests.next = time.Now().Add(1500 * time.Millisecond)
			fileRequests.Unlock()
			return ctx.Err()
		}
		fileRequests.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func DocumentPause() time.Duration {
	fileRequests.Lock()
	defer fileRequests.Unlock()
	if fileRequests.penalty == 0 {
		return 0
	}
	return max(0, time.Until(fileRequests.next))
}

func recordFileResponse(resp *http.Response) {
	fileRequests.Lock()
	defer fileRequests.Unlock()
	now := time.Now()
	if resp.StatusCode != http.StatusTooManyRequests {
		if resp.StatusCode == 200 && fileRequests.next.Before(now.Add(2*time.Second)) {
			fileRequests.penalty = 0
		}
		return
	}
	delay := min(15*time.Minute, max(30*time.Second, fileRequests.penalty*2))
	fileRequests.penalty = delay
	raw := resp.Header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(raw, 10, 31); err == nil {
		delay = max(delay, time.Duration(seconds)*time.Second)
	} else if until, err := http.ParseTime(raw); err == nil {
		delay = max(delay, until.Sub(now))
	}
	if until := now.Add(min(delay, 24*time.Hour)); until.After(fileRequests.next) {
		fileRequests.next = until
	}
}
