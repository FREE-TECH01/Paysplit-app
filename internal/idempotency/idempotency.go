// Package idempotency stores the replay records behind manual money
// endpoints (issue 07, spec §11). A client that retries with the same
// Idempotency-Key and the same body replays the stored response instead of
// executing the action again; the same key with a different body conflicts.
// Keys are scoped by User and route and expire after 24 hours. A claim whose
// process died before completing it stays in flight until its key expires;
// the daily cleanup job reclaims it then.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FREE-TECH01/Paysplit-app/internal/id"
)

const (
	// TTL is how long a key and its stored response live.
	TTL = 24 * time.Hour
	// pendingWait bounds how long a caller waits for an in-flight claim with
	// the same key, and pendingPoll is the interval between checks.
	pendingWait = 30 * time.Second
	pendingPoll = 25 * time.Millisecond
)

// State is the outcome of claiming a key.
type State int

const (
	// StateExecute means the key was claimed: the caller must run the action
	// and then Complete or Discard the claim.
	StateExecute State = iota
	// StateReplay means the key already has a stored response for the same
	// request body.
	StateReplay
	// StateConflict means the key was used with a different request body.
	StateConflict
)

func (s State) String() string {
	switch s {
	case StateExecute:
		return "execute"
	case StateReplay:
		return "replay"
	case StateConflict:
		return "conflict"
	default:
		return fmt.Sprintf("State(%d)", int(s))
	}
}

// ErrPending reports that a claim is still in flight and did not finish
// within the wait deadline. The action was not executed by this caller.
var ErrPending = errors.New("idempotency: request still in flight")

// Response is the stored status and body of a completed request.
type Response struct {
	Status int
	Body   []byte
}

// Claim is the result of claiming an idempotency key.
type Claim struct {
	// ID identifies the claim row. It is only meaningful for StateExecute:
	// the caller passes it to Complete or Discard once the action finishes.
	ID       string
	State    State
	Response Response
}

// Store persists idempotency claims against a PostgreSQL pool.
type Store struct {
	pool *pgxpool.Pool
	ttl  time.Duration
}

// NewStore returns a store whose keys expire after TTL (24 hours).
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, ttl: TTL}
}

// requestHash derives the fingerprint a replay is compared against.
func requestHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Claim reserves a key for a User and route. A fresh claim returns
// StateExecute; a known key with the same body returns StateReplay with the
// stored response; a known key with a different body returns StateConflict.
// A claim whose action is still running is waited on until it completes.
func (s *Store) Claim(ctx context.Context, userID, route, key string, body []byte) (*Claim, error) {
	if userID == "" || route == "" || key == "" {
		return nil, fmt.Errorf("idempotency: user, route, and key are required")
	}
	hash := requestHash(body)
	now := time.Now().UTC()
	deadline := now.Add(pendingWait)

	for {
		claimID, err := id.New("ik_")
		if err != nil {
			return nil, err
		}
		inserted, err := s.insert(ctx, claimID, userID, route, key, hash, now)
		if err != nil {
			return nil, err
		}
		if inserted {
			return &Claim{ID: claimID, State: StateExecute}, nil
		}

		existing, err := s.load(ctx, userID, route, key)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			// The row vanished between the insert and the read (cleanup);
			// the insert above will claim it on the next pass.
			continue
		}
		if existing.requestHash != hash {
			return &Claim{State: StateConflict}, nil
		}
		if !existing.expiresAt.After(time.Now().UTC()) {
			// The key expired; an expired key may be reused (spec §11). The
			// expiry guard makes only one of two concurrent reclaimers win.
			taken, err := s.takeover(ctx, existing.rowID, hash, now)
			if err != nil {
				return nil, err
			}
			if taken {
				return &Claim{ID: existing.rowID, State: StateExecute}, nil
			}
			continue
		}
		if existing.responseStatus != nil {
			return &Claim{
				State: StateReplay,
				Response: Response{
					Status: *existing.responseStatus,
					Body:   existing.responseBody,
				},
			}, nil
		}
		// The action behind this key is still running: wait for it to
		// complete rather than execute the action a second time.
		if time.Now().After(deadline) {
			return nil, ErrPending
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pendingPoll):
		}
	}
}

// Complete stores the response for a claim so retries can replay it.
func (s *Store) Complete(ctx context.Context, claimID string, status int, body []byte) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE idempotency_keys SET response_status = $2, response_body = $3 WHERE id = $1`,
		claimID, status, body)
	if err != nil {
		return fmt.Errorf("idempotency: complete claim: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("idempotency: claim %q not found", claimID)
	}
	return nil
}

// Discard removes a claim whose action failed, so the client may retry with
// the same key and execute again.
func (s *Store) Discard(ctx context.Context, claimID string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE id = $1`, claimID); err != nil {
		return fmt.Errorf("idempotency: discard claim: %w", err)
	}
	return nil
}

// Cleanup deletes expired keys and returns how many it removed. The daily
// lifecycle job calls it; keys are also refused once expired even between
// cleanups.
func (s *Store) Cleanup(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM idempotency_keys WHERE expires_at <= $1`, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("idempotency: cleanup: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (s *Store) insert(ctx context.Context, claimID, userID, route, key, hash string, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO idempotency_keys
		 (id, user_id, route, idempotency_key, request_hash, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (user_id, route, idempotency_key) DO NOTHING`,
		claimID, userID, route, key, hash, now.Add(s.ttl))
	if err != nil {
		return false, fmt.Errorf("idempotency: claim key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

type existingKey struct {
	rowID          string
	requestHash    string
	responseStatus *int
	responseBody   []byte
	expiresAt      time.Time
}

func (s *Store) load(ctx context.Context, userID, route, key string) (*existingKey, error) {
	var existing existingKey
	err := s.pool.QueryRow(ctx,
		`SELECT id, request_hash, response_status, response_body, expires_at
		 FROM idempotency_keys WHERE user_id = $1 AND route = $2 AND idempotency_key = $3`,
		userID, route, key).Scan(&existing.rowID, &existing.requestHash, &existing.responseStatus,
		&existing.responseBody, &existing.expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("idempotency: load key: %w", err)
	}
	return &existing, nil
}

// takeover renews an expired key for the same request. The expiry guard keeps
// two concurrent reclaimers from both executing.
func (s *Store) takeover(ctx context.Context, rowID, hash string, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE idempotency_keys
		 SET request_hash = $2, response_status = NULL, response_body = NULL, expires_at = $3
		 WHERE id = $1 AND expires_at <= $3`,
		rowID, hash, now.Add(s.ttl))
	if err != nil {
		return false, fmt.Errorf("idempotency: takeover key: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
