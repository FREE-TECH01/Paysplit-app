package httpapi

import (
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/history"
)

// historyRoutes mounts the history endpoints (spec §9 endpoint surface): the
// transaction list and detail, the receipt, and the CSV statement. Every
// route is scoped to the authenticated User's own movements.
func (a *api) historyRoutes(router chi.Router) {
	router.Route("/transactions", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Get("/", a.handleTransactionList)
		r.Get("/{id}", a.handleTransactionGet)
		r.Get("/{id}/receipt", a.handleTransactionReceipt)
	})
	router.With(a.authenticate).Get("/statements", a.handleStatement)
}

// handleTransactionList pages the User's movements oldest first (story 81).
func (a *api) handleTransactionList(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	q := r.URL.Query()

	filter, err := parseHistoryFilter(q)
	if err != nil {
		WriteError(w, r, a.logger, Validation(err.Error()))
		return
	}
	after, err := parseHistoryCursor(q.Get("cursor"))
	if err != nil {
		WriteError(w, r, a.logger, Validation("The cursor is not valid. Use the cursor from the previous page."))
		return
	}
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 {
			WriteError(w, r, a.logger, Validation("The limit must be a positive number."))
			return
		}
	}

	transactions, err := a.history.Transactions(r.Context(), authCtx.user.ID, filter, after, limit)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	body := map[string]any{"transactions": transactionPayloads(transactions)}
	if len(transactions) == limit {
		last := transactions[len(transactions)-1]
		if cursor, encErr := encodeHistoryCursor(&last); encErr == nil {
			body["next_cursor"] = cursor
		}
	}
	WriteJSON(w, http.StatusOK, body)
}

// handleTransactionGet reads one movement with its business context
// (story 82).
func (a *api) handleTransactionGet(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	transaction, err := a.history.Transaction(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeHistoryError(w, r, a.logger, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"transaction": transactionPayload(transaction)})
}

// handleTransactionReceipt renders one movement as JSON by default or as a
// readable HTML page when the client asks for it (stories 86 and 87).
func (a *api) handleTransactionReceipt(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	transaction, err := a.history.Transaction(r.Context(), authCtx.user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeHistoryError(w, r, a.logger, err)
		return
	}
	if r.URL.Query().Get("format") == "html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if execErr := receiptTemplate.Execute(w, transaction); execErr != nil {
			a.logger.Error("receipt render failed", "error_type", fmt.Sprintf("%T", execErr))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"receipt": transactionPayload(transaction)})
}

// handleStatement streams the User's Salary Account statement for a date
// range as CSV: opening balance, movements with a running balance, and the
// closing balance (stories 84 and 85). Amounts are integer kobo with an
// explicit currency column, never floats.
func (a *api) handleStatement(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	q := r.URL.Query()
	if format := q.Get("format"); format != "" && format != "csv" {
		WriteError(w, r, a.logger, Validation("The only statement format is csv."))
		return
	}
	from, err := parseStatementTime(q.Get("from"), "from")
	if err != nil {
		WriteError(w, r, a.logger, Validation(err.Error()))
		return
	}
	to, err := parseStatementTime(q.Get("to"), "to")
	if err != nil {
		WriteError(w, r, a.logger, Validation(err.Error()))
		return
	}

	statement, err := a.history.Statement(r.Context(), authCtx.user.ID, from, to)
	if err != nil {
		switch {
		case errors.Is(err, history.ErrPeriodTooLong):
			WriteError(w, r, a.logger, Validation("A statement period is capped at twelve months."))
		case errors.Is(err, history.ErrInvalidRange):
			WriteError(w, r, a.logger, Validation("The statement end must be after its start."))
		default:
			writeHistoryError(w, r, a.logger, err)
		}
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=\"statement-%s-%s.csv\"",
			statement.From.Format("20060102"), statement.To.Format("20060102")))
	w.WriteHeader(http.StatusOK)
	writeStatementCSV(w, statement)
}

func writeStatementCSV(w http.ResponseWriter, statement *history.Statement) {
	writer := csv.NewWriter(w)
	_ = writer.Write([]string{"type", "occurred_at", "reference", "description", "direction", "amount_minor", "currency", "balance_minor"})
	_ = writer.Write([]string{"opening", "", "", "", "", "", statement.Currency,
		strconv.FormatInt(statement.OpeningBalance, 10)})
	for _, movement := range statement.Movements {
		_ = writer.Write([]string{"movement", movement.CreatedAt.Format(time.RFC3339),
			movement.Reference, movement.Description, movement.Direction,
			strconv.FormatInt(movement.AmountMinor, 10), movement.Currency,
			strconv.FormatInt(movement.BalanceAfter, 10)})
	}
	_ = writer.Write([]string{"closing", "", "", "", "", "", statement.Currency,
		strconv.FormatInt(statement.ClosingBalance, 10)})
	writer.Flush()
}

func writeHistoryError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	switch {
	case errors.Is(err, history.ErrNotFound):
		WriteError(w, r, logger, NotFound("No such transaction."))
	default:
		WriteError(w, r, logger, Internal(err))
	}
}

// parseHistoryFilter reads the from, to, and direction query parameters.
// From is inclusive and To exclusive; both are RFC 3339 timestamps.
func parseHistoryFilter(q queryValues) (history.Filter, error) {
	filter := history.Filter{}
	var err error
	if filter.From, err = parseOptionalTime(q.Get("from"), "from"); err != nil {
		return filter, err
	}
	if filter.To, err = parseOptionalTime(q.Get("to"), "to"); err != nil {
		return filter, err
	}
	if direction := q.Get("direction"); direction != "" {
		if direction != history.DirectionIn && direction != history.DirectionOut {
			return filter, errors.New("The direction must be in or out.")
		}
		filter.Direction = direction
	}
	return filter, nil
}

// queryValues is the slice of url.Values the filter parser reads.
type queryValues interface {
	Get(key string) string
}

func parseOptionalTime(raw, name string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("The %s must be an RFC 3339 timestamp.", name)
	}
	return &parsed, nil
}

func parseStatementTime(raw, name string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, fmt.Errorf("The statement needs a %s timestamp.", name)
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("The %s must be an RFC 3339 timestamp.", name)
	}
	return parsed, nil
}

// parseHistoryCursor decodes the opaque cursor a page ends with.
func parseHistoryCursor(raw string) (*history.Cursor, error) {
	if raw == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, errors.New("invalid cursor")
	}
	var payload struct {
		CreatedAt time.Time `json:"created_at"`
		ID        string    `json:"id"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.ID == "" || payload.CreatedAt.IsZero() {
		return nil, errors.New("incomplete cursor")
	}
	return &history.Cursor{CreatedAt: payload.CreatedAt, ID: payload.ID}, nil
}

// encodeHistoryCursor encodes the cursor a page ends with.
func encodeHistoryCursor(transaction *history.Transaction) (string, error) {
	encoded, err := json.Marshal(struct {
		CreatedAt time.Time `json:"created_at"`
		ID        string    `json:"id"`
	}{transaction.CreatedAt, transaction.ID})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

func transactionPayloads(transactions []history.Transaction) []map[string]any {
	payloads := make([]map[string]any, 0, len(transactions))
	for i := range transactions {
		payloads = append(payloads, transactionPayload(&transactions[i]))
	}
	return payloads
}

func transactionPayload(transaction *history.Transaction) map[string]any {
	return map[string]any{
		"id":                 transaction.ID,
		"kind":               transaction.Kind,
		"reference":          transaction.Reference,
		"description":        transaction.Description,
		"direction":          transaction.Direction,
		"amount_minor":       transaction.AmountMinor,
		"currency":           transaction.Currency,
		"source":             transaction.Source,
		"destination":        transaction.Destination,
		"status":             transaction.Status,
		"provider_reference": transaction.ProviderReference,
		"created_at":         transaction.CreatedAt.Format(time.RFC3339),
	}
}

// receiptTemplate is the HTML receipt view (story 86): a small, self-contained
// document a User can read or print without a download.
var receiptTemplate = template.Must(template.New("receipt").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>PaySplit receipt {{.ID}}</title>
<style>body{font-family:system-ui,sans-serif;max-width:34rem;margin:2rem auto;color:#1a1a2e}
h1{font-size:1.4rem}dt{font-weight:600;margin-top:.75rem}dd{margin:0 0 .25rem 0}
.amount{font-size:1.6rem;font-weight:700}</style></head>
<body>
<h1>PaySplit receipt</h1>
<p class="amount">{{.AmountMinor}} {{.Currency}}</p>
<dl>
<dt>Direction</dt><dd>{{.Direction}}</dd>
<dt>Status</dt><dd>{{.Status}}</dd>
<dt>From</dt><dd>{{.Source}}</dd>
<dt>To</dt><dd>{{.Destination}}</dd>
<dt>Reference</dt><dd>{{.Reference}}</dd>
{{if .ProviderReference}}<dt>Provider reference</dt><dd>{{.ProviderReference}}</dd>{{end}}
<dt>Date</dt><dd>{{.CreatedAt.Format "2006-01-02 15:04 UTC"}}</dd>
</dl>
</body>
</html>`))
