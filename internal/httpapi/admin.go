package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/admin"
	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
	"github.com/FREE-TECH01/Paysplit-app/internal/provider"
)

// adminRoutes registers the separate admin login and the admin-only surface
// (spec §14). There is deliberately no admin registration endpoint.
func (a *api) adminRoutes(router chi.Router) {
	router.Route("/admin", func(r chi.Router) {
		r.Post("/auth/login", a.handleAdminLogin)

		r.Group(func(r chi.Router) {
			r.Use(a.adminAuthenticate)
			// Every admin action after authentication is audit-logged.
			r.Use(a.auditAdminAction)

			r.Get("/me", a.handleAdminMe)
			r.Patch("/me", a.handleAdminPatchMe)
			r.With(a.limitAuth).Post("/me/password", a.handleAdminChangePassword)

			r.Get("/users", a.handleAdminListUsers)
			r.Get("/users/{id}", a.handleAdminUserDetail)

			r.Get("/salary-transactions", a.handleAdminSalaryTransactions)

			// A Salary Pay-in is a manual money intent, so it is keyed: a
			// retried request replays its Pay-in rather than creating a
			// second one (spec §11).
			r.With(a.requireIdempotencyKey).Post("/pay-ins", a.handleAdminCreatePayIn)
			r.Get("/pay-ins", a.handleAdminListPayIns)
			r.Get("/pay-ins/{id}", a.handleAdminGetPayIn)
			r.Post("/pay-ins/{id}/simulate-credit", a.handleAdminSimulateCredit)
		})
	})
}

type adminContext struct{}

// adminAuthenticate admits only an admin-scoped token bound to an active
// session and an account with the admin role. A User token is rejected here,
// just as an admin token is rejected on User routes.
func (a *api) adminAuthenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
			return
		}
		claims, err := auth.ParseAccessToken(a.jwtSecret, token)
		if err != nil {
			WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
			return
		}
		if claims.Role != auth.RoleAdmin {
			WriteError(w, r, a.logger, Forbidden("Admin access is required for this route."))
			return
		}
		session, err := a.store.FindSession(r.Context(), claims.SessionID)
		if err != nil || session.UserID != claims.Subject {
			WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
			return
		}
		user, err := a.store.GetUserByID(r.Context(), session.UserID)
		if err != nil || user.Role != auth.RoleAdmin {
			WriteError(w, r, a.logger, Forbidden("Admin access is required for this route."))
			return
		}
		ctx := context.WithValue(r.Context(), authContextKey{}, authContext{user: user, session: session})
		ctx = context.WithValue(ctx, adminContext{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func adminUserSummaryPayload(user admin.UserSummary) map[string]any {
	var verifiedAt any
	if user.EmailVerifiedAt != nil {
		verifiedAt = user.EmailVerifiedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"id":                    user.ID,
		"first_name":            user.FirstName,
		"last_name":             user.LastName,
		"email":                 user.Email,
		"email_verified_at":     verifiedAt,
		"kyc_status":            user.KYCStatus,
		"salary_account_status": user.SalaryAccountStatus,
		"created_at":            user.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func adminUserDetailPayload(detail *admin.UserDetail) map[string]any {
	payload := adminUserSummaryPayload(detail.UserSummary)
	if detail.SalaryAccount == nil {
		payload["salary_account"] = nil
		return payload
	}
	var expectedDay any
	if detail.SalaryAccount.ExpectedSalaryDay != nil {
		expectedDay = *detail.SalaryAccount.ExpectedSalaryDay
	}
	payload["salary_account"] = map[string]any{
		"account_number":      detail.SalaryAccount.AccountNumber,
		"account_name":        detail.SalaryAccount.AccountName,
		"bank_name":           detail.SalaryAccount.BankName,
		"status":              detail.SalaryAccount.Status,
		"expected_salary_day": expectedDay,
	}
	return payload
}

func adminPayInPayload(payIn *admin.PayIn) map[string]any {
	var confirmedAt any
	if payIn.ConfirmedAt != nil {
		confirmedAt = payIn.ConfirmedAt.UTC().Format(time.RFC3339)
	}
	payload := map[string]any{
		"id":                    payIn.ID,
		"user_id":               payIn.UserID,
		"user":                  map[string]any{"id": payIn.UserID, "first_name": payIn.UserFirstName, "last_name": payIn.UserLastName, "email": payIn.UserEmail},
		"salary_account_number": payIn.SalaryAccountNumber,
		"amount_minor":          payIn.AmountMinor,
		"currency":              payIn.Currency,
		"status":                payIn.Status,
		"provider":              payIn.Provider,
		"provider_reference":    payIn.ProviderReference,
		"demo_bank_url":         payIn.DemoBankURL,
		"test_mode":             payIn.TestMode,
		"salary_payment_id":     nullableString(payIn.SalaryPaymentID),
		"created_at":            payIn.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at":            payIn.UpdatedAt.UTC().Format(time.RFC3339),
		"confirmed_at":          confirmedAt,
	}
	return payload
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (a *api) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		WriteError(w, r, a.logger, Validation("An email address and password are required."))
		return
	}
	session, user, refresh, err := a.store.Login(r.Context(), req.Email, req.Password)
	if err != nil || user.Role != auth.RoleAdmin {
		// A customer account cannot authenticate here, and the response does
		// not reveal which part failed.
		WriteError(w, r, a.logger, Unauthorized("Invalid admin credentials."))
		return
	}
	access, err := auth.MintAccessTokenForRole(a.jwtSecret, user.ID, session.ID, auth.RoleAdmin, auth.AccessTokenTTL)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	a.recordAdminAudit(r, user.ID, "admin.login", "admin/session", map[string]any{"session_id": session.ID})
	WriteJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    int(auth.AccessTokenTTL.Seconds()),
		"admin":         adminSelfPayload(user),
	})
}

func adminSelfPayload(user *auth.User) map[string]any {
	return map[string]any{
		"id":         user.ID,
		"first_name": user.FirstName,
		"last_name":  user.LastName,
		"email":      user.Email,
		"role":       user.Role,
		"created_at": user.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at": user.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (a *api) handleAdminMe(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"admin": adminSelfPayload(authCtx.user)})
}

func (a *api) handleAdminPatchMe(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
		return
	}
	var req patchMeRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.FirstName == nil && req.LastName == nil {
		WriteError(w, r, a.logger, Validation("Nothing to update. Provide first_name and/or last_name."))
		return
	}
	first := authCtx.user.FirstName
	last := authCtx.user.LastName
	if req.FirstName != nil {
		first = *req.FirstName
	}
	if req.LastName != nil {
		last = *req.LastName
	}
	updated, err := a.store.UpdateProfile(r.Context(), authCtx.user.ID, first, last)
	if err != nil {
		if auth.IsValidation(err) {
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"admin": adminSelfPayload(updated)})
}

func (a *api) handleAdminChangePassword(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
		return
	}
	var req changePasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" {
		WriteError(w, r, a.logger, Validation("The current password is required."))
		return
	}
	if req.Password != req.ConfirmPassword {
		WriteError(w, r, a.logger, Validation("Password and confirm password do not match."))
		return
	}
	if err := a.store.ChangePassword(r.Context(), authCtx.user.ID, req.CurrentPassword, req.Password, authCtx.session.ID); err != nil {
		switch {
		case auth.IsInvalidCredentials(err):
			WriteError(w, r, a.logger, Unauthorized("The current password is incorrect."))
		case auth.IsValidation(err):
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"message": "Your password has been changed. Other sessions were revoked.",
	})
}

func (a *api) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := a.admin.ListUsers(r.Context(), r.URL.Query().Get("search"), queryLimit(r))
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	payload := make([]map[string]any, 0, len(users))
	for _, user := range users {
		payload = append(payload, adminUserSummaryPayload(user))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"users": payload})
}

func (a *api) handleAdminUserDetail(w http.ResponseWriter, r *http.Request) {
	detail, err := a.admin.GetUserDetail(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("The User was not found."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": adminUserDetailPayload(detail)})
}

func (a *api) handleAdminSalaryTransactions(w http.ResponseWriter, r *http.Request) {
	transactions, err := a.admin.ListSalaryTransactions(r.Context(), r.URL.Query().Get("search"), queryLimit(r))
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	payload := make([]map[string]any, 0, len(transactions))
	for _, tx := range transactions {
		entry := map[string]any{
			"id":                     tx.ID,
			"user_id":                tx.UserID,
			"user":                   map[string]any{"id": tx.UserID, "first_name": tx.UserFirstName, "last_name": tx.UserLastName, "email": tx.UserEmail},
			"provider":               tx.Provider,
			"provider_reference":     tx.ProviderReference,
			"pay_cycle":              tx.PayCycle,
			"amount_minor":           tx.AmountMinor,
			"allocated_minor":        tx.AllocatedMinor,
			"remaining_minor":        tx.RemainingMinor,
			"currency":               tx.Currency,
			"split_execution_status": tx.SplitExecutionStatus,
			"occurred_at":            tx.OccurredAt.UTC().Format(time.RFC3339),
			"created_at":             tx.CreatedAt.UTC().Format(time.RFC3339),
		}
		payload = append(payload, entry)
	}
	WriteJSON(w, http.StatusOK, map[string]any{"salary_transactions": payload})
}

type adminCreatePayInRequest struct {
	UserID      string `json:"user_id"`
	AmountMinor int64  `json:"amount_minor"`
}

func (a *api) handleAdminCreatePayIn(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Admin authentication is required."))
		return
	}
	var req adminCreatePayInRequest
	if !decodeBody(w, r, &req) {
		return
	}
	payIn, err := a.admin.CreatePayIn(r.Context(), authCtx.user.ID, req.UserID, req.AmountMinor)
	if err != nil {
		switch {
		case errors.Is(err, admin.ErrNoActiveAccount):
			WriteError(w, r, a.logger, Validation("The User has no active Salary Account."))
		case admin.IsValidation(err):
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"pay_in": adminPayInPayload(payIn)})
}

func (a *api) handleAdminListPayIns(w http.ResponseWriter, r *http.Request) {
	payIns, err := a.admin.ListPayIns(r.Context(), r.URL.Query().Get("status"), queryLimit(r))
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	payload := make([]map[string]any, 0, len(payIns))
	for i := range payIns {
		payload = append(payload, adminPayInPayload(&payIns[i]))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"pay_ins": payload})
}

func (a *api) handleAdminGetPayIn(w http.ResponseWriter, r *http.Request) {
	payIn, err := a.admin.GetPayIn(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("The Salary Pay-in was not found."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"pay_in": adminPayInPayload(payIn)})
}

// handleAdminSimulateCredit is the documented test-only fallback (spec §14):
// it builds the charge.success event a demo bank would send, signs it with the
// payment adapter, and runs it through the same webhook handler. The response
// is labelled test_mode.
func (a *api) handleAdminSimulateCredit(w http.ResponseWriter, r *http.Request) {
	payIn, err := a.admin.GetPayIn(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			WriteError(w, r, a.logger, NotFound("The Salary Pay-in was not found."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	if payIn.Status != admin.StatusPending {
		WriteError(w, r, a.logger, Conflict("This Salary Pay-in is no longer pending."))
		return
	}
	if a.paymentSigner == nil || !a.paymentWebhookSecretSet {
		WriteError(w, r, a.logger, Conflict("simulate-credit is available only in test mode with a configured payment webhook secret."))
		return
	}
	if payIn.SalaryAccountNumber == "" {
		WriteError(w, r, a.logger, Conflict("The User has no active Salary Account."))
		return
	}
	if err := a.admin.MarkTestMode(r.Context(), payIn.ID); err != nil {
		if errors.Is(err, admin.ErrNotPending) {
			WriteError(w, r, a.logger, Conflict("This Salary Pay-in is no longer pending."))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}

	event := provider.PaymentEvent{
		EventID:     "simulate_" + payIn.ID,
		Type:        paymentEventChargeSuccess,
		Reference:   payIn.ProviderReference,
		AmountMinor: payIn.AmountMinor,
		Currency:    payIn.Currency,
		Destination: payIn.SalaryAccountNumber,
		OccurredAt:  time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	headers := a.paymentSigner.SignWebhook(body)
	req := r.Clone(r.Context())
	req.Header = headers
	a.processPaymentWebhook(w, req, body, true)
}

func queryLimit(r *http.Request) int {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil {
		return 0
	}
	return limit
}

// auditRecorder captures the response status so the audit row can record the
// outcome without buffering the body.
type auditRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *auditRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.status = status
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(status)
}

func (r *auditRecorder) Write(body []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(body)
}

func (a *api) auditAdminAction(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := &auditRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)

		authCtx, _ := authFromContext(r.Context())
		actorID := ""
		if authCtx.user != nil {
			actorID = authCtx.user.ID
		}
		pattern := chi.RouteContext(r.Context()).RoutePattern()
		a.recordAdminAudit(r, actorID, strings.ToLower(r.Method)+" "+pattern, r.URL.Path,
			map[string]any{"status": recorder.status})
	})
}

func (a *api) recordAdminAudit(r *http.Request, actorID, action, resource string, diff map[string]any) {
	if a.admin == nil {
		return
	}
	ip := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		ip = host
	}
	if err := a.admin.RecordAudit(r.Context(), admin.AuditEntry{
		ActorID:   actorID,
		ActorRole: auth.RoleAdmin,
		Action:    action,
		Resource:  resource,
		Diff:      diff,
		IP:        ip,
		UserAgent: r.UserAgent(),
		RequestID: RequestIDFromContext(r.Context()),
	}); err != nil {
		a.logger.Warn("admin audit record failed", "action", action, "error_type", fmt.Sprintf("%T", err))
	}
}
