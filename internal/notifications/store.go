package notifications

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store reads and mutates the User's notifications and preferences.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore builds a Store over a pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Notification is one row of the outbox as the User sees it.
type Notification struct {
	ID        string
	Type      string
	Title     string
	Body      string
	Channel   string
	EventKey  string
	Class     string
	Status    string
	ReadAt    *time.Time
	CreatedAt time.Time
}

// List returns the User's in-app notifications, newest first. The email
// channel is a delivery queue, not a feed: it never appears here.
func (s *Store) List(ctx context.Context, userID string, unreadOnly bool, limit int) ([]Notification, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := `SELECT id, type, title, body, channel, event_key, class, status, read_at, created_at
	          FROM notifications
	          WHERE user_id = $1 AND channel = $2`
	args := []any{userID, ChannelInApp}
	if unreadOnly {
		query += " AND read_at IS NULL"
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT $" + fmt.Sprint(len(args)+1)
	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("notifications: list: %w", err)
	}
	defer rows.Close()

	notifications := []Notification{}
	for rows.Next() {
		n := Notification{}
		if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.Channel,
			&n.EventKey, &n.Class, &n.Status, &n.ReadAt, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("notifications: scan: %w", err)
		}
		notifications = append(notifications, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notifications: list: %w", err)
	}
	return notifications, nil
}

// MarkRead marks one of the User's notifications read. Another User's
// notification does not exist for them.
func (s *Store) MarkRead(ctx context.Context, userID, notificationID string) (*Notification, error) {
	n, err := s.pool.Exec(ctx,
		`UPDATE notifications SET read_at = now()
		 WHERE id = $1 AND user_id = $2 AND channel = $3 AND read_at IS NULL`,
		notificationID, userID, ChannelInApp)
	if err != nil {
		return nil, fmt.Errorf("notifications: mark read: %w", err)
	}
	if n.RowsAffected() == 0 {
		// Either it is not the User's or it is already read; both read the
		// same way: load what exists for the owner.
		var exists bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM notifications WHERE id = $1 AND user_id = $2 AND channel = $3)`,
			notificationID, userID, ChannelInApp).Scan(&exists); err != nil {
			return nil, fmt.Errorf("notifications: check ownership: %w", err)
		}
		if !exists {
			return nil, ErrNotFound
		}
	}
	return s.load(ctx, userID, notificationID)
}

func (s *Store) load(ctx context.Context, userID, notificationID string) (*Notification, error) {
	n := Notification{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, type, title, body, channel, event_key, class, status, read_at, created_at
		 FROM notifications WHERE id = $1 AND user_id = $2`,
		notificationID, userID).Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.Channel,
		&n.EventKey, &n.Class, &n.Status, &n.ReadAt, &n.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("notifications: load: %w", err)
	}
	return &n, nil
}

// Preference is one matrix event's mute state for the User.
type Preference struct {
	EventKey  string
	Muted     bool
	Mandatory bool
}

// Preferences returns the full matrix with the User's current mute state:
// an event without a preference row is unmuted.
func (s *Store) Preferences(ctx context.Context, userID string) ([]Preference, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT p.event_key, p.muted
		 FROM notification_preferences p WHERE p.user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("notifications: preferences: %w", err)
	}
	defer rows.Close()

	muted := map[string]bool{}
	for rows.Next() {
		var eventKey string
		var isMuted bool
		if err := rows.Scan(&eventKey, &isMuted); err != nil {
			return nil, fmt.Errorf("notifications: scan preference: %w", err)
		}
		muted[eventKey] = isMuted
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notifications: preferences: %w", err)
	}

	// The list is keyed, so the client sees a stable order: sorted by event
	// key, never reshuffled when preferences change.
	preferences := make([]Preference, 0, len(Matrix))
	for _, event := range Matrix {
		preferences = append(preferences, Preference{
			EventKey: event.Key, Muted: muted[event.Key], Mandatory: event.Mandatory,
		})
	}
	sort.Slice(preferences, func(i, j int) bool { return preferences[i].EventKey < preferences[j].EventKey })
	return preferences, nil
}

// SetPreferenceOwn mutes or unmutes one event for the User in its own
// transaction: the HTTP layer's single-statement path.
func (s *Store) SetPreferenceOwn(ctx context.Context, userID, eventKey string, muted bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("notifications: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.SetPreference(ctx, tx, userID, eventKey, muted); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("notifications: commit preference: %w", err)
	}
	return nil
}

// SetPreference mutes or unmutes one optional event for the User, inside the
// caller's transaction. Muting a mandatory notice is refused (story 97).
func (s *Store) SetPreference(ctx context.Context, tx pgx.Tx, userID, eventKey string, muted bool) error {
	event, ok := Matrix[eventKey]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownEvent, eventKey)
	}
	if event.Mandatory && muted {
		return ErrMandatoryImmutable
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO notification_preferences (user_id, event_key, muted, updated_at)
		 VALUES ($1, $2, $3, now())
		 ON CONFLICT (user_id, event_key)
		 DO UPDATE SET muted = EXCLUDED.muted, updated_at = now()`,
		userID, eventKey, muted); err != nil {
		return fmt.Errorf("notifications: set preference: %w", err)
	}
	return nil
}
