package notification

import (
	"sync"
	"time"

	"github.com/tphakala/birdnet-go/internal/errors"
)

// telegramRetryRetention bounds how long an unfinished notification is remembered.
// It only has to outlast the dispatcher's retries, which give up without telling
// the provider.
const telegramRetryRetention = time.Hour

// telegramRetryState lets one notification with several destinations be retried
// without repeating the destinations that are already settled. The zero value is
// ready to use.
type telegramRetryState struct {
	mu      sync.Mutex
	pending map[string]telegramRetryEntry // by notification ID
}

// telegramRetryEntry is the outcome of the destinations that need no retry, by
// position: nil for a delivery, or the error of a failure that is final.
type telegramRetryEntry struct {
	settled map[int]error
	at      time.Time
}

// run calls every send that an earlier attempt for the same notification has not
// settled, all at once: they share the dispatcher's deadline, so one stalled
// destination must not use up the time of the others. It returns an error to retry
// if there is one, otherwise the first final error, so a final failure in one
// destination does not cancel another's retry.
func (r *telegramRetryState) run(notificationID string, sends []func() error) error {
	settled := r.take(notificationID)
	errs := make([]error, len(sends))
	var wg sync.WaitGroup
	for i, send := range sends {
		if err, done := settled[i]; done {
			errs[i] = err
			continue
		}
		wg.Go(func() { errs[i] = send() })
	}
	wg.Wait()

	var finalErr, retryErr error
	for i, err := range errs {
		if isRetryableSendError(err) {
			if retryErr == nil {
				retryErr = err
			}
			continue
		}
		settled[i] = err
		if finalErr == nil {
			finalErr = err
		}
	}
	if retryErr == nil {
		return finalErr
	}
	r.keep(notificationID, settled)
	return retryErr
}

// take removes and returns what is settled for the notification.
func (r *telegramRetryState) take(notificationID string) map[int]error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.pending[notificationID]
	if !ok {
		return make(map[int]error)
	}
	delete(r.pending, notificationID)
	return entry.settled
}

// keep stores what is settled for the next attempt and drops abandoned entries. A
// notification without an ID cannot be recognized again, so nothing is kept.
func (r *telegramRetryState) keep(notificationID string, settled map[int]error) {
	if notificationID == "" {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = make(map[string]telegramRetryEntry)
	}
	for id, entry := range r.pending {
		if now.Sub(entry.at) > telegramRetryRetention {
			delete(r.pending, id)
		}
	}
	r.pending[notificationID] = telegramRetryEntry{settled: settled, at: now}
}

// isRetryableSendError mirrors the dispatcher's retry decision: an error is
// retryable unless the provider says otherwise or it is a timeout or an unfollowed
// redirect, after which the message may have been delivered.
func isRetryableSendError(err error) bool {
	if err == nil || isTimeoutError(err) || isUnfollowedRedirect(err) {
		return false
	}
	if perr, ok := errors.AsType[*providerError](err); ok {
		return perr.Retryable
	}
	return true
}
