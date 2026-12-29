package meds

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"resusledger/internal/core"
)

func Register(mux *http.ServeMux, app *core.App) {
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) { orderCreate(w, r, app) })
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) { orderGet(w, r, app, r.PathValue("id")) })
	mux.HandleFunc("POST /orders/{id}/review", func(w http.ResponseWriter, r *http.Request) { orderReview(w, r, app, r.PathValue("id")) })
	mux.HandleFunc("POST /orders/{id}/cosign", func(w http.ResponseWriter, r *http.Request) { orderCosign(w, r, app, r.PathValue("id")) })
	mux.HandleFunc("POST /orders/{id}/void", func(w http.ResponseWriter, r *http.Request) { orderVoid(w, r, app, r.PathValue("id")) })
	mux.HandleFunc("POST /orders/{id}/administer", func(w http.ResponseWriter, r *http.Request) { orderAdminister(w, r, app, r.PathValue("id")) })
}

type orderRow struct {
	ID             string    `json:"id"`
	EncounterID    string    `json:"encounter_id"`
	Zone           string    `json:"zone"`
	Drug           string    `json:"drug"`
	DoseMCG        int       `json:"dose_mcg"`
	Status         string    `json:"status"`
	PlacedBy       string    `json:"placed_by"`
	ReviewedBy     *string   `json:"reviewed_by"`
	CosignedBy     *string   `json:"cosigned_by"`
	AdministeredBy *string   `json:"administered_by"`
	VoidedBy       *string   `json:"voided_by"`
	VoidReason     *string   `json:"void_reason"`
	PayloadHash    string    `json:"payload_hash"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

const orderCols = "id, encounter_id, zone, drug, dose_mcg, status, placed_by, reviewed_by, cosigned_by, administered_by, voided_by, void_reason, payload_hash, created_at, updated_at"

func scanOrder(sc interface{ Scan(...any) error }) (*orderRow, error) {
	var o orderRow
	var rev, cos, adm, void, reason sql.NullString
	if err := sc.Scan(&o.ID, &o.EncounterID, &o.Zone, &o.Drug, &o.DoseMCG, &o.Status, &o.PlacedBy, &rev, &cos, &adm, &void, &reason, &o.PayloadHash, &o.CreatedAt, &o.UpdatedAt); err != nil {
		return nil, err
	}
	if rev.Valid {
		s := rev.String
		o.ReviewedBy = &s
	}
	if cos.Valid {
		s := cos.String
		o.CosignedBy = &s
	}
	if adm.Valid {
		s := adm.String
		o.AdministeredBy = &s
	}
	if void.Valid {
		s := void.String
		o.VoidedBy = &s
	}
	if reason.Valid {
		s := reason.String
		o.VoidReason = &s
	}
	return &o, nil
}

func lockOrder(tx *sql.Tx, id string) (*orderRow, error) {
	o, err := scanOrder(tx.QueryRow("SELECT "+orderCols+" FROM orders WHERE id=$1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.Err(http.StatusNotFound, "order_not_found", id)
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

type orderIn struct {
	ID          string          `json:"id"`
	EncounterID string          `json:"encounter_id"`
	Zone        string          `json:"zone"`
	Drug        string          `json:"drug"`
	DoseMCG     json.RawMessage `json:"dose_mcg"`
}

func orderCreate(w http.ResponseWriter, r *http.Request, app *core.App) {
	actor, _, err := core.RequireRole(r, "physician")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in orderIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	for name, val := range map[string]string{"encounter_id": in.EncounterID, "zone": in.Zone, "drug": in.Drug} {
		if val == "" {
			core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", name))
			return
		}
	}
	if len(in.DoseMCG) == 0 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "dose_mcg"))
		return
	}
	if strings.TrimSpace(string(in.DoseMCG)) == "\"\"" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "empty_field", "dose_mcg"))
		return
	}
	var dose int64
	if err := json.Unmarshal(in.DoseMCG, &dose); err != nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "dose_mcg must be an integer number of micrograms"))
		return
	}
	if dose <= 0 || dose > 5000 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "dose_mcg must be within 1..5000"))
		return
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	if err := core.CheckWritableZone(ctx, tx, in.EncounterID, in.Zone); err != nil {
		core.Fail(w, err)
		return
	}
	id := in.ID
	if id == "" {
		id = core.NewID("ord")
	}
	payloadHash := core.SHA256Hex(core.MustJSON(map[string]any{"encounter_id": in.EncounterID, "zone": in.Zone, "drug": in.Drug, "dose_mcg": dose, "placed_by": actor}))
	if _, err := tx.ExecContext(ctx, "INSERT INTO orders(id, encounter_id, zone, drug, dose_mcg, status, placed_by, payload_hash, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,'placed',$6,$7,now(),now())",
		id, in.EncounterID, in.Zone, in.Drug, dose, actor, payloadHash); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "order.placed", id, map[string]any{"encounter_id": in.EncounterID, "drug": in.Drug, "dose_mcg": dose}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	o, err := scanOrder(app.DB.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, o)
}

func orderGet(w http.ResponseWriter, r *http.Request, app *core.App, id string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	o, err := scanOrder(app.DB.QueryRowContext(r.Context(), "SELECT "+orderCols+" FROM orders WHERE id=$1", id))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "order_not_found", id))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, o)
}

func orderReview(w http.ResponseWriter, r *http.Request, app *core.App, id string) {
	actor, _, err := core.RequireRole(r, "pharmacist")
	if err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	o, err := lockOrder(tx, id)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if o.Status != "placed" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "review requires status placed, got "+o.Status))
		return
	}
	if o.PlacedBy == actor {
		core.Fail(w, core.Err(http.StatusConflict, "same_actor", "the prescriber cannot review the same order"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE orders SET status='reviewed', reviewed_by=$1, updated_at=now() WHERE id=$2", actor, id); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "order.reviewed", id, map[string]any{"encounter_id": o.EncounterID}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	o, err = scanOrder(app.DB.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, o)
}

func orderCosign(w http.ResponseWriter, r *http.Request, app *core.App, id string) {
	actor, _, err := core.RequireRole(r, "physician")
	if err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	o, err := lockOrder(tx, id)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if o.Status != "reviewed" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "cosign requires status reviewed, got "+o.Status))
		return
	}
	if o.PlacedBy == actor || (o.ReviewedBy != nil && *o.ReviewedBy == actor) {
		core.Fail(w, core.Err(http.StatusConflict, "same_actor", "co-sign must be a different clinician from prescriber and reviewer"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE orders SET status='cosigned', cosigned_by=$1, updated_at=now() WHERE id=$2", actor, id); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "order.cosigned", id, map[string]any{"encounter_id": o.EncounterID}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	o, err = scanOrder(app.DB.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, o)
}

type voidIn struct {
	Reason string `json:"reason"`
}

func orderVoid(w http.ResponseWriter, r *http.Request, app *core.App, id string) {
	actor, _, err := core.RequireRole(r, "physician")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in voidIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if strings.TrimSpace(in.Reason) == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "void requires a reason"))
		return
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	o, err := lockOrder(tx, id)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if o.Status != "placed" && o.Status != "reviewed" && o.Status != "cosigned" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "void requires an unadministered order, got "+o.Status))
		return
	}
	if o.PlacedBy == actor {
		core.Fail(w, core.Err(http.StatusConflict, "same_actor", "the prescriber cannot void the same order"))
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE orders SET status='voided', voided_by=$1, void_reason=$2, updated_at=now() WHERE id=$3", actor, in.Reason, id); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "order.voided", id, map[string]any{"encounter_id": o.EncounterID, "reason": in.Reason}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	o, err = scanOrder(app.DB.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, o)
}

type adminRow struct {
	ID             string    `json:"id"`
	OrderID        string    `json:"order_id"`
	EncounterID    string    `json:"encounter_id"`
	IdempotencyKey string    `json:"idempotency_key"`
	PayloadHash    string    `json:"payload_hash"`
	DoseMCG        int       `json:"dose_mcg"`
	WeightKG       int       `json:"weight_kg"`
	NurseID        string    `json:"nurse_id"`
	Effective      bool      `json:"effective"`
	CreatedAt      time.Time `json:"created_at"`
}

const adminCols = "id, order_id, encounter_id, idempotency_key, payload_hash, dose_mcg, weight_kg, nurse_id, effective, created_at"

func scanAdmin(sc interface{ Scan(...any) error }) (*adminRow, error) {
	var a adminRow
	if err := sc.Scan(&a.ID, &a.OrderID, &a.EncounterID, &a.IdempotencyKey, &a.PayloadHash, &a.DoseMCG, &a.WeightKG, &a.NurseID, &a.Effective, &a.CreatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

type adminIn struct {
	IdempotencyKey *string `json:"idempotency_key"`
	Simulate       string  `json:"simulate"`
}

func currentWeight(ctx interface { QueryRow(string, ...any) *sql.Row }, encounter string) (int, error) {
	var raw string
	err := ctx.QueryRow("SELECT vitals::text FROM triage_versions WHERE encounter_id=$1 ORDER BY version DESC LIMIT 1", encounter).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, core.Err(http.StatusConflict, "weight_missing", "no triage weight recorded for encounter")
	}
	if err != nil {
		return 0, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return 0, err
	}
	f, ok := m["weight_kg"].(float64)
	if !ok {
		return 0, core.Err(http.StatusConflict, "weight_missing", "latest triage has no weight_kg")
	}
	kg := int(f)
	if kg < 1 || kg > 300 {
		return 0, core.Err(http.StatusUnprocessableEntity, "weight_out_of_range", "weight_kg must be 1..300 where dose dosing is computed")
	}
	return kg, nil
}

func orderAdminister(w http.ResponseWriter, r *http.Request, app *core.App, id string) {
	actor, _, err := core.RequireRole(r, "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in adminIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.IdempotencyKey == nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "idempotency_key"))
		return
	}
	if strings.TrimSpace(*in.IdempotencyKey) == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "empty_field", "idempotency_key"))
		return
	}
	if in.Simulate != "" && in.Simulate != "outbox_fail" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "simulate only accepts outbox_fail"))
		return
	}
	key := *in.IdempotencyKey
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	o, err := lockOrder(tx, id)
	if err != nil {
		core.Fail(w, err)
		return
	}
	kg, err := currentWeight(tx, o.EncounterID)
	if err != nil {
		core.Fail(w, err)
		return
	}
	payloadHash := core.SHA256Hex(core.MustJSON(map[string]any{"order_id": o.ID, "dose_mcg": o.DoseMCG, "weight_kg": kg, "order_hash": o.PayloadHash}))
	existing, err := scanAdmin(tx.QueryRow("SELECT "+adminCols+" FROM administrations WHERE idempotency_key=$1", key))
	if err == nil {
		if existing.OrderID == o.ID && existing.PayloadHash == payloadHash {
			if err := tx.Commit(); err != nil {
				core.Fail(w, err)
				return
			}
			core.WriteJSON(w, http.StatusOK, map[string]any{"duplicate": true, "administration": existing, "order": o})
			return
		}
		core.Fail(w, core.Err(http.StatusConflict, "idempotency_conflict", "idempotency_key was already used with a different payload"))
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, err)
		return
	}
	if o.Status == "administered" {
		core.Fail(w, core.Err(http.StatusConflict, "already_administered", "order already has an effective administration"))
		return
	}
	if o.Status != "cosigned" {
		core.Fail(w, core.Err(http.StatusConflict, "invalid_transition", "administer requires status cosigned, got "+o.Status))
		return
	}
	if o.DoseMCG > kg*10 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "dose_exceeds_limit", "dose exceeds 10 micrograms per kilogram"))
		return
	}
	rows, err := tx.Query("SELECT substance FROM allergy_versions a WHERE encounter_id=$1 AND status='active' AND version=(SELECT MAX(version) FROM allergy_versions b WHERE b.encounter_id=a.encounter_id AND b.substance=a.substance)", o.EncounterID)
	if err != nil {
		core.Fail(w, err)
		return
	}
	allergic := false
	for rows.Next() {
		var substance string
		if err := rows.Scan(&substance); err == nil && strings.EqualFold(strings.TrimSpace(substance), strings.TrimSpace(o.Drug)) {
			allergic = true
		}
	}
	_ = rows.Close()
	if allergic {
		core.Fail(w, core.Err(http.StatusConflict, "allergy_conflict", "active allergy blocks this drug"))
		return
	}
	adminID := core.NewID("adm")
	if _, err := tx.ExecContext(ctx, "INSERT INTO administrations(id, order_id, encounter_id, idempotency_key, payload_hash, dose_mcg, weight_kg, nurse_id, effective, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,true,now())",
		adminID, o.ID, o.EncounterID, key, payloadHash, o.DoseMCG, kg, actor); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE orders SET status='administered', administered_by=$1, updated_at=now() WHERE id=$2", actor, o.ID); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "order.administered", o.ID, map[string]any{"encounter_id": o.EncounterID, "dose_mcg": o.DoseMCG, "weight_kg": kg}); err != nil {
		core.Fail(w, err)
		return
	}
	topic := "resus.order.administered"
	if in.Simulate == "outbox_fail" {
		topic = "fail"
	}
	payload := core.MustJSON(map[string]any{"event": "order.administered", "order_id": o.ID, "encounter_id": o.EncounterID, "dose_mcg": o.DoseMCG, "weight_kg": kg, "nurse_id": actor, "at": time.Now().UTC().Format(time.RFC3339Nano)})
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(topic, key, payload) VALUES ($1,$2,$3::jsonb)", topic, o.ID, string(payload)); err != nil {
		if in.Simulate == "outbox_fail" {
			core.Fail(w, core.Err(http.StatusServiceUnavailable, "outbox_failed", "outbox insert failed; the whole administration was rolled back"))
			return
		}
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	a, err := scanAdmin(app.DB.QueryRowContext(ctx, "SELECT "+adminCols+" FROM administrations WHERE id=$1", adminID))
	if err != nil {
		core.Fail(w, err)
		return
	}
	o2, err := scanOrder(app.DB.QueryRowContext(ctx, "SELECT "+orderCols+" FROM orders WHERE id=$1", o.ID))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, map[string]any{"duplicate": false, "administration": a, "order": o2})
}
