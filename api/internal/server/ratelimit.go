package server

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/kubespaces-io/kubespaces/api/internal/auth"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
)

const (
	maxRateSubjects = 8192
	rateSubjectTTL  = time.Hour
	ratePrunePeriod = time.Minute
)

type rateKind uint8

const (
	rateRead rateKind = iota
	rateMutation
	rateTenantCreate
	rateTenantDelete
	rateInvitation
	rateKinds
)

type budget struct {
	capacity float64
	period   time.Duration
}

type bucket struct {
	tokens float64
	last   time.Time
}

type subjectBudget struct {
	lastSeen time.Time
	buckets  [rateKinds]bucket
}

type rateLimiter struct {
	mu sync.Mutex

	budgets    [rateKinds]budget
	subjects   map[string]*subjectBudget
	overflow   subjectBudget
	nextPrune  time.Time
	maxTracked int
	now        func() time.Time
}

func newRateLimiter(cfg config.RateLimits) *rateLimiter {
	return &rateLimiter{
		budgets: [rateKinds]budget{
			rateRead:         {float64(cfg.ReadsPerMinute), time.Minute},
			rateMutation:     {float64(cfg.MutationsPerMinute), time.Minute},
			rateTenantCreate: {float64(cfg.TenantCreatesPerMinute), time.Minute},
			rateTenantDelete: {float64(cfg.TenantDeletesPerMinute), time.Minute},
			rateInvitation:   {float64(cfg.InvitationsPerHour), time.Hour},
		},
		subjects:   make(map[string]*subjectBudget),
		maxTracked: maxRateSubjects,
		now:        time.Now,
	}
}

// retryAfter returns zero for an allowed request and otherwise a wait in seconds.
func (l *rateLimiter) retryAfter(subject string, kind rateKind) int {
	b := l.budgets[kind]
	if b.capacity == 0 {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !now.Before(l.nextPrune) {
		for key, existing := range l.subjects {
			if now.Sub(existing.lastSeen) >= rateSubjectTTL {
				delete(l.subjects, key)
			}
		}
		l.nextPrune = now.Add(ratePrunePeriod)
	}

	s := l.subjects[subject]
	if s == nil {
		if len(l.subjects) >= l.maxTracked {
			// Share a limited overflow budget rather than evict an active
			// subject and let it gain a fresh bucket immediately.
			s = &l.overflow
		} else {
			s = &subjectBudget{}
			l.subjects[subject] = s
		}
	}
	s.lastSeen = now

	state := &s.buckets[kind]
	refillPerSecond := b.capacity / b.period.Seconds()
	if state.last.IsZero() {
		state.tokens = b.capacity
	} else {
		elapsed := max(0, now.Sub(state.last).Seconds())
		state.tokens = min(b.capacity, state.tokens+elapsed*refillPerSecond)
	}
	state.last = now
	if state.tokens >= 1 {
		state.tokens--
		return 0
	}
	return max(1, int(math.Ceil((1-state.tokens)/refillPerSecond)))
}

func (l *rateLimiter) middlewareFor(kind rateKind) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			l.serve(kind, next, w, r)
		})
	}
}

func (l *rateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := rateMutation
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			kind = rateRead
		}
		l.serve(kind, next, w, r)
	})
}

func (l *rateLimiter) serve(kind rateKind, next http.Handler, w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok || claims == nil || claims.Subject == "" {
		respondError(w, http.StatusUnauthorized, "missing authentication")
		return
	}
	if seconds := l.retryAfter(claims.Subject, kind); seconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		w.Header().Set("Cache-Control", "no-store")
		respondError(w, http.StatusTooManyRequests, "request rate limit exceeded")
		return
	}
	next.ServeHTTP(w, r)
}
