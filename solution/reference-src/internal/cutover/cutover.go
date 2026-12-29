package cutover

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"resusledger/internal/core"
)

type cutoverSvc struct {
	app       *core.App
	once      sync.Once
	legacy    *sql.DB
	legacyErr error
}

func (s *cutoverSvc) lidb() (*sql.DB, error) {
	s.once.Do(func() {
		s.legacy, s.legacyErr = core.OpenMySQL()
	})
	if s.legacyErr != nil {
		return nil, core.Err(http.StatusServiceUnavailable, "legacy_unavailable", s.legacyErr.Error())
	}
	return s.legacy, nil
}

func Register(mux *http.ServeMux, app *core.App) {
	s := &cutoverSvc{app: app}
	mux.HandleFunc("POST /critical", s.criticalCreate)
	mux.HandleFunc("POST /critical/sweep", s.criticalSweep)
	mux.HandleFunc("POST /critical/{id}/ack", s.criticalAck)
	mux.HandleFunc("GET /critical/{id}", s.criticalGet)
	mux.HandleFunc("POST /transfers", s.transferCreate)
	mux.HandleFunc("POST /transfers/{id}/sign-from", s.transferSignFrom)
	mux.HandleFunc("POST /transfers/{id}/sign-to", s.transferSignTo)
	mux.HandleFunc("GET /transfers/{id}", s.transferGet)
	mux.HandleFunc("GET /patients/{id}/disclosure", s.disclosure)
	mux.HandleFunc("GET /audit/verify", s.auditVerify)
	mux.HandleFunc("POST /migration/run", s.migrationRun)
	mux.HandleFunc("POST /migration/reconcile", s.migrationReconcile)
	mux.HandleFunc("POST /migration/cutover", s.cutoverApply)
	mux.HandleFunc("POST /migration/rollback", s.cutoverRollback)
	mux.HandleFunc("GET /migration/state", s.migrationState)
}

func ns(v sql.NullString) *string {
	if v.Valid {
		s := v.String
		return &s
	}
	return nil
}

func nt(v sql.NullTime) *time.Time {
	if v.Valid {
		t := v.Time
		return &t
	}
	return nil
}

// ---------------- critical values ----------------

type criticalRow struct {
	ID          string     `json:"id"`
	EncounterID string     `json:"encounter_id"`
	Analyte     string     `json:"analyte"`
	Value       string     `json:"value"`
	NotifiedTo  string     `json:"notified_to"`
	CreatedAt   time.Time  `json:"created_at"`
	AckBy       *string    `json:"ack_by"`
	AckAt       *time.Time `json:"ack_at"`
	EscalatedAt *time.Time `json:"escalated_at"`
	EscalatedTo *string    `json:"escalated_to"`
}

const criticalCols = "id, encounter_id, analyte, value, notified_to, created_at, ack_by, ack_at, escalated_at, escalated_to"

func scanCritical(sc interface{ Scan(...any) error }) (*criticalRow, error) {
	var c criticalRow
	var ackBy, escTo sql.NullString
	var ackAt, escAt sql.NullTime
	if err := sc.Scan(&c.ID, &c.EncounterID, &c.Analyte, &c.Value, &c.NotifiedTo, &c.CreatedAt, &ackBy, &ackAt, &escAt, &escTo); err != nil {
		return nil, err
	}
	c.AckBy = ns(ackBy)
	c.AckAt = nt(ackAt)
	c.EscalatedAt = nt(escAt)
	c.EscalatedTo = ns(escTo)
	return &c, nil
}

type criticalIn struct {
	ID          string `json:"id"`
	EncounterID string `json:"encounter_id"`
	Analyte     string `json:"analyte"`
	Value       string `json:"value"`
	NotifiedTo  string `json:"notified_to"`
	At          string `json:"at"`
}

func (s *cutoverSvc) criticalCreate(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in criticalIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	for name, val := range map[string]string{"encounter_id": in.EncounterID, "analyte": in.Analyte, "value": in.Value, "notified_to": in.NotifiedTo} {
		if strings.TrimSpace(val) == "" {
			core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", name))
			return
		}
	}
	at := time.Now().UTC()
	if in.At != "" {
		at, err = core.ParseUTC(in.At)
		if err != nil {
			core.Fail(w, err)
			return
		}
	}
	id := in.ID
	if id == "" {
		id = core.NewID("crit")
	}
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	var enc int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE encounter_id=$1", in.EncounterID).Scan(&enc); err != nil {
		core.Fail(w, err)
		return
	}
	if enc == 0 {
		core.Fail(w, core.Err(http.StatusNotFound, "encounter_not_found", in.EncounterID))
		return
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO critical_values(id, encounter_id, analyte, value, notified_to, created_at) VALUES ($1,$2,$3,$4,$5,$6)", id, in.EncounterID, in.Analyte, in.Value, in.NotifiedTo, at); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO critical_events(value_id, event, actor, at, detail) VALUES ($1,'notified',$2,$3,$4::jsonb)", id, actor, at, string(core.MustJSON(map[string]any{"notified_to": in.NotifiedTo}))); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "critical.notified", id, map[string]any{"encounter_id": in.EncounterID, "analyte": in.Analyte, "notified_to": in.NotifiedTo}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanCritical(s.app.DB.QueryRowContext(ctx, "SELECT "+criticalCols+" FROM critical_values WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, row)
}

type sweepIn struct {
	Now string `json:"now"`
}

func (s *cutoverSvc) criticalSweep(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse", "auditor")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in sweepIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.Now == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "now"))
		return
	}
	now, err := core.ParseUTC(in.Now)
	if err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id, notified_to, created_at FROM critical_values WHERE ack_by IS NULL AND escalated_at IS NULL ORDER BY id ASC FOR UPDATE")
	if err != nil {
		core.Fail(w, err)
		return
	}
	type cand struct {
		id         string
		notifiedTo string
		createdAt  time.Time
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.notifiedTo, &c.createdAt); err != nil {
			_ = rows.Close()
			core.Fail(w, err)
			return
		}
		cands = append(cands, c)
	}
	_ = rows.Close()
	ids := []string{}
	for _, c := range cands {
		escAt := c.createdAt.Add(15 * time.Minute)
		if !now.After(escAt) {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE critical_values SET escalated_at=$1, escalated_to='rapid_response' WHERE id=$2", escAt, c.id); err != nil {
			core.Fail(w, err)
			return
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO critical_events(value_id, event, actor, at, detail) VALUES ($1,'escalated',$2,$3,$4::jsonb)", c.id, "system", escAt, string(core.MustJSON(map[string]any{"to": "rapid_response", "original_notified_to": c.notifiedTo}))); err != nil {
			core.Fail(w, err)
			return
		}
		if err := core.Audit(ctx, tx, actor, "critical.escalated", c.id, map[string]any{"escalated_to": "rapid_response"}); err != nil {
			core.Fail(w, err)
			return
		}
		ids = append(ids, c.id)
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"escalated": len(ids), "ids": ids})
}

type ackIn struct {
	At string `json:"at"`
}

func (s *cutoverSvc) criticalAck(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	id := r.PathValue("id")
	var in ackIn
	if r.ContentLength != 0 {
		if err := core.Decode(r, &in); err != nil {
			core.Fail(w, err)
			return
		}
	}
	at := time.Now().UTC()
	if in.At != "" {
		at, err = core.ParseUTC(in.At)
		if err != nil {
			core.Fail(w, err)
			return
		}
	}
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	row, err := scanCritical(tx.QueryRowContext(ctx, "SELECT "+criticalCols+" FROM critical_values WHERE id=$1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "critical_not_found", id))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	if row.NotifiedTo != actor {
		if err := core.Audit(ctx, tx, actor, "critical.ack_denied", id, map[string]any{"reason": "not_recipient"}); err != nil {
			core.Fail(w, err)
			return
		}
		if err := tx.Commit(); err != nil {
			core.Fail(w, err)
			return
		}
		core.Fail(w, core.Err(http.StatusForbidden, "not_recipient", "only the notified recipient can acknowledge"))
		return
	}
	if row.EscalatedAt != nil {
		core.Fail(w, core.Err(http.StatusConflict, "already_escalated", "record already escalated; acknowledgement is closed"))
		return
	}
	if row.AckBy != nil {
		if *row.AckBy == actor {
			if err := tx.Commit(); err != nil {
				core.Fail(w, err)
				return
			}
			core.WriteJSON(w, http.StatusOK, map[string]any{"duplicate": true, "critical": row})
			return
		}
		core.Fail(w, core.Err(http.StatusConflict, "already_acked", "record was acknowledged by another actor"))
		return
	}
	if at.Before(row.CreatedAt) {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "ack_before_notify", "ack time precedes notification"))
		return
	}
	if at.Sub(row.CreatedAt) > 15*time.Minute {
		core.Fail(w, core.Err(http.StatusConflict, "ack_window_expired", "acknowledgement window has expired"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE critical_values SET ack_by=$1, ack_at=$2 WHERE id=$3", actor, at, id); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO critical_events(value_id, event, actor, at, detail) VALUES ($1,'acked',$2,$3,$4::jsonb)", id, actor, at, string(core.MustJSON(map[string]any{"minutes": at.Sub(row.CreatedAt).Minutes()}))); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "critical.acked", id, map[string]any{"encounter_id": row.EncounterID}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err = scanCritical(s.app.DB.QueryRowContext(ctx, "SELECT "+criticalCols+" FROM critical_values WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"duplicate": false, "critical": row})
}

func (s *cutoverSvc) criticalGet(w http.ResponseWriter, r *http.Request) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	row, err := scanCritical(s.app.DB.QueryRowContext(ctx, "SELECT "+criticalCols+" FROM critical_values WHERE id=$1", id))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "critical_not_found", id))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	rows, err := s.app.DB.QueryContext(ctx, "SELECT id, event, actor, at, detail::text FROM critical_events WHERE value_id=$1 ORDER BY id ASC", id)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer rows.Close()
	events := []map[string]any{}
	for rows.Next() {
		var eid int64
		var event, eactor, at, detail string
		if err := rows.Scan(&eid, &event, &eactor, &at, &detail); err != nil {
			core.Fail(w, err)
			return
		}
		events = append(events, map[string]any{"id": eid, "event": event, "actor": eactor, "at": at, "detail": json.RawMessage(detail)})
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"critical": row, "events": events})
}

// ---------------- transfers / handoffs ----------------

type transferRow struct {
	ID           string     `json:"id"`
	EncounterID  string     `json:"encounter_id"`
	FromZone     string     `json:"from_zone"`
	ToZone       string     `json:"to_zone"`
	Status       string     `json:"status"`
	RequestedBy  string     `json:"requested_by"`
	FromSignedBy *string    `json:"from_signed_by"`
	FromSignedAt *time.Time `json:"from_signed_at"`
	ToSignedBy   *string    `json:"to_signed_by"`
	ToSignedAt   *time.Time `json:"to_signed_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

const transferCols = "id, encounter_id, from_zone, to_zone, status, requested_by, from_signed_by, from_signed_at, to_signed_by, to_signed_at, created_at"

func scanTransfer(sc interface{ Scan(...any) error }) (*transferRow, error) {
	var t transferRow
	var fsb, tsb sql.NullString
	var fsa, tsa sql.NullTime
	if err := sc.Scan(&t.ID, &t.EncounterID, &t.FromZone, &t.ToZone, &t.Status, &t.RequestedBy, &fsb, &fsa, &tsb, &tsa, &t.CreatedAt); err != nil {
		return nil, err
	}
	t.FromSignedBy = ns(fsb)
	t.FromSignedAt = nt(fsa)
	t.ToSignedBy = ns(tsb)
	t.ToSignedAt = nt(tsa)
	return &t, nil
}

type transferIn struct {
	ID          string `json:"id"`
	EncounterID string `json:"encounter_id"`
	ToZone      string `json:"to_zone"`
}

func (s *cutoverSvc) transferCreate(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in transferIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.EncounterID == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "encounter_id"))
		return
	}
	if in.ToZone == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "to_zone"))
		return
	}
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	var current string
	err = tx.QueryRowContext(ctx, "SELECT current_zone FROM encounters WHERE encounter_id=$1 FOR UPDATE", in.EncounterID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "encounter_not_found", in.EncounterID))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	if in.ToZone == current {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_zone", "destination equals current zone"))
		return
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM transfers WHERE encounter_id=$1 AND status IN ('pending_from','pending_to')", in.EncounterID).Scan(&active); err != nil {
		core.Fail(w, err)
		return
	}
	if active > 0 {
		core.Fail(w, core.Err(http.StatusConflict, "transfer_active", "an active transfer already exists for this encounter"))
		return
	}
	id := in.ID
	if id == "" {
		id = core.NewID("trf")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO transfers(id, encounter_id, from_zone, to_zone, status, requested_by, created_at) VALUES ($1,$2,$3,$4,'pending_from',$5,now())", id, in.EncounterID, current, in.ToZone, actor); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "transfer.requested", id, map[string]any{"encounter_id": in.EncounterID, "from_zone": current, "to_zone": in.ToZone}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanTransfer(s.app.DB.QueryRowContext(ctx, "SELECT "+transferCols+" FROM transfers WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, row)
}

func (s *cutoverSvc) transferSignFrom(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	row, err := scanTransfer(tx.QueryRowContext(ctx, "SELECT "+transferCols+" FROM transfers WHERE id=$1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "transfer_not_found", id))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	if row.Status != "pending_from" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "sign-from requires pending_from, got "+row.Status))
		return
	}
	if row.RequestedBy == actor {
		core.Fail(w, core.Err(http.StatusConflict, "same_actor", "the requester cannot sign the source side"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE transfers SET status='pending_to', from_signed_by=$1, from_signed_at=now() WHERE id=$2", actor, id); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "transfer.from_signed", id, map[string]any{"encounter_id": row.EncounterID}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err = scanTransfer(s.app.DB.QueryRowContext(ctx, "SELECT "+transferCols+" FROM transfers WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, row)
}

func (s *cutoverSvc) transferSignTo(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	row, err := scanTransfer(tx.QueryRowContext(ctx, "SELECT "+transferCols+" FROM transfers WHERE id=$1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "transfer_not_found", id))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	if row.Status != "pending_to" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "sign-to requires pending_to (sign-from first), got "+row.Status))
		return
	}
	if row.RequestedBy == actor || (row.FromSignedBy != nil && *row.FromSignedBy == actor) {
		core.Fail(w, core.Err(http.StatusConflict, "same_actor", "the receiving signature must be a different clinician"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE transfers SET status='completed', to_signed_by=$1, to_signed_at=now() WHERE id=$2", actor, id); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE encounters SET current_zone=$1 WHERE encounter_id=$2", row.ToZone, row.EncounterID); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "transfer.completed", id, map[string]any{"encounter_id": row.EncounterID, "from_zone": row.FromZone, "to_zone": row.ToZone}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err = scanTransfer(s.app.DB.QueryRowContext(ctx, "SELECT "+transferCols+" FROM transfers WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, row)
}

func (s *cutoverSvc) transferGet(w http.ResponseWriter, r *http.Request) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanTransfer(s.app.DB.QueryRowContext(r.Context(), "SELECT "+transferCols+" FROM transfers WHERE id=$1", r.PathValue("id")))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "transfer_not_found", r.PathValue("id")))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, row)
}

// ---------------- disclosure / audit verify ----------------

func (s *cutoverSvc) disclosure(w http.ResponseWriter, r *http.Request) {
	actor, err := core.ActorID(r)
	if err != nil {
		core.Fail(w, err)
		return
	}
	role := core.Role(r)
	purpose := r.URL.Query().Get("purpose")
	patientID := r.PathValue("id")
	ctx := r.Context()
	if purpose == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_purpose", "purpose query parameter is required"))
		return
	}
	allowed := map[string]map[string]bool{
		"physician":  {"treatment": true},
		"nurse":      {"treatment": true},
		"billing":    {"billing": true},
		"researcher": {"research": true},
		"auditor":    {"audit": true},
	}
	deny := func(code string) {
		_, _ = s.app.DB.ExecContext(ctx, "INSERT INTO access_log(actor_id, role, purpose, patient_id, outcome, fields, at) VALUES ($1,$2,$3,$4,'denied','[]',now())", actor, role, purpose, patientID)
		_ = core.AuditJSON(ctx, s.app.DB, actor, "access.denied", patientID, map[string]any{"role": role, "purpose": purpose, "reason": code})
		core.Fail(w, core.Err(http.StatusForbidden, code, "role/purpose combination is not permitted"))
	}
	if allowed[role] == nil || !allowed[role][purpose] {
		deny("forbidden_purpose")
		return
	}
	var name, sex, mrn string
	var dob string
	var blood sql.NullString
	err = s.app.DB.QueryRowContext(ctx, "SELECT name, dob::text, sex, mrn, blood_type FROM patients WHERE patient_id=$1", patientID).Scan(&name, &dob, &sex, &mrn, &blood)
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "patient_not_found", patientID))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	fields := map[string]any{}
	switch role {
	case "physician", "nurse":
		encs, err := s.patientEncounters(ctx, patientID)
		if err != nil {
			core.Fail(w, err)
			return
		}
		allergies := []map[string]any{}
		arows, err := s.app.DB.QueryContext(ctx, "SELECT DISTINCT ON (substance) substance, reaction, status FROM allergy_versions a WHERE encounter_id IN (SELECT encounter_id FROM encounters WHERE patient_id=$1) ORDER BY substance, version DESC", patientID)
		if err != nil {
			core.Fail(w, err)
			return
		}
		for arows.Next() {
			var subst, reaction, status string
			if err := arows.Scan(&subst, &reaction, &status); err != nil {
				_ = arows.Close()
				core.Fail(w, err)
				return
			}
			allergies = append(allergies, map[string]any{"substance": subst, "reaction": reaction, "status": status})
		}
		_ = arows.Close()
		fields = map[string]any{"patient_id": patientID, "name": name, "dob": dob, "sex": sex, "mrn": mrn, "blood_type": blood.String, "encounters": encs, "allergies": allergies}
	case "billing":
		encs, err := s.patientEncounters(ctx, patientID)
		if err != nil {
			core.Fail(w, err)
			return
		}
		minimal := []map[string]any{}
		for _, e := range encs {
			minimal = append(minimal, map[string]any{"encounter_id": e["encounter_id"], "arrival_ts": e["arrival_ts"]})
		}
		fields = map[string]any{"patient_id": patientID, "name": name, "dob": dob, "mrn": mrn, "encounters": minimal}
	case "researcher":
		var count int
		if err := s.app.DB.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE patient_id=$1", patientID).Scan(&count); err != nil {
			core.Fail(w, err)
			return
		}
		pseudo := core.SHA256Hex([]byte("resus-pseudo:" + patientID))[:16]
		fields = map[string]any{"subject_pseudo": pseudo, "age_band": ageBand(dob), "sex": sex, "encounter_count": count}
	case "auditor":
		var count int
		if err := s.app.DB.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE patient_id=$1", patientID).Scan(&count); err != nil {
			core.Fail(w, err)
			return
		}
		fields = map[string]any{"patient_id": patientID, "encounter_count": count}
	}
	keys := []string{}
	for k := range fields {
		keys = append(keys, k)
	}
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO access_log(actor_id, role, purpose, patient_id, outcome, fields, at) VALUES ($1,$2,$3,$4,'allowed',$5,now())", actor, role, purpose, patientID, string(core.MustJSON(keys))); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "access.allowed", patientID, map[string]any{"role": role, "purpose": purpose, "fields": keys}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"role": role, "purpose": purpose, "fields": fields})
}

func (s *cutoverSvc) patientEncounters(ctx context.Context, patientID string) ([]map[string]any, error) {
	rows, err := s.app.DB.QueryContext(ctx, "SELECT encounter_id, arrival_ts, current_zone FROM encounters WHERE patient_id=$1 ORDER BY encounter_id", patientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, zone string
		var at time.Time
		if err := rows.Scan(&id, &at, &zone); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"encounter_id": id, "arrival_ts": at, "current_zone": zone})
	}
	return out, rows.Err()
}

func ageBand(dob string) string {
	t, err := time.Parse("2006-01-02", dob)
	if err != nil {
		return "unknown"
	}
	ref := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	age := ref.Year() - t.Year()
	if ref.Month() < t.Month() || (ref.Month() == t.Month() && ref.Day() < t.Day()) {
		age--
	}
	switch {
	case age < 18:
		return "0-17"
	case age < 40:
		return "18-39"
	case age < 65:
		return "40-64"
	default:
		return "65+"
	}
}

func (s *cutoverSvc) auditVerify(w http.ResponseWriter, r *http.Request) {
	if _, _, err := core.RequireRole(r, "auditor", "admin"); err != nil {
		core.Fail(w, err)
		return
	}
	res, err := core.VerifyAudit(r.Context(), s.app.DB)
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, res)
}
