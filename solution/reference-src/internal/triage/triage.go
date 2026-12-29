package triage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"resusledger/internal/core"
)

func Register(mux *http.ServeMux, app *core.App) {
	mux.HandleFunc("POST /triage/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { triageCreate(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("PUT /triage/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { overwriteForbidden(w) })
	mux.HandleFunc("GET /triage/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { triageList(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("GET /triage/{encounter}/current", func(w http.ResponseWriter, r *http.Request) { triageCurrent(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("GET /triage/{encounter}/weight", func(w http.ResponseWriter, r *http.Request) { triageWeight(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("POST /allergy/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { allergyCreate(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("PUT /allergy/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { overwriteForbidden(w) })
	mux.HandleFunc("GET /allergy/{encounter}/versions", func(w http.ResponseWriter, r *http.Request) { allergyList(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("POST /clock/{encounter}/anchors", func(w http.ResponseWriter, r *http.Request) { clockCreate(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("GET /clock/{encounter}/anchors", func(w http.ResponseWriter, r *http.Request) { clockList(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("PUT /clock/{encounter}/anchors", func(w http.ResponseWriter, r *http.Request) { appendOnly(w) })
	mux.HandleFunc("DELETE /clock/{encounter}/anchors", func(w http.ResponseWriter, r *http.Request) { appendOnly(w) })
	mux.HandleFunc("POST /green/{encounter}/activate", func(w http.ResponseWriter, r *http.Request) { greenActivate(w, r, app, r.PathValue("encounter")) })
	mux.HandleFunc("GET /green/{encounter}", func(w http.ResponseWriter, r *http.Request) { greenList(w, r, app, r.PathValue("encounter")) })
}

func overwriteForbidden(w http.ResponseWriter) {
	core.Fail(w, core.Err(http.StatusConflict, "overwrite_forbidden", "version chain rows are immutable; append a new version"))
}

func appendOnly(w http.ResponseWriter) {
	core.Fail(w, core.Err(http.StatusConflict, "append_only", "clock anchors are append-only; post a correction"))
}

type vitalSpec struct {
	name    string
	integer bool
	min     float64
	max     float64
}

var vitalSpecs = []vitalSpec{
	{"hr", true, 20, 300},
	{"sbp", true, 50, 260},
	{"dbp", true, 20, 180},
	{"rr", true, 4, 80},
	{"spo2", true, 50, 100},
	{"temp_c", false, 30, 45},
	{"weight_kg", true, 1, 300},
}

func parseVitals(m map[string]json.RawMessage) (map[string]any, error) {
	if m == nil {
		return nil, core.Err(http.StatusUnprocessableEntity, "missing_field", "vitals")
	}
	out := map[string]any{}
	for _, s := range vitalSpecs {
		raw, ok := m[s.name]
		if !ok {
			return nil, core.Err(http.StatusUnprocessableEntity, "missing_field", "vitals."+s.name)
		}
		if strings.TrimSpace(string(raw)) == "\"\"" {
			return nil, core.Err(http.StatusUnprocessableEntity, "empty_field", "vitals."+s.name)
		}
		if s.integer {
			var iv int64
			if err := json.Unmarshal(raw, &iv); err != nil {
				return nil, core.Err(http.StatusUnprocessableEntity, "invalid_field", "vitals."+s.name+" must be an integer")
			}
			f := float64(iv)
			if f < s.min || f > s.max {
				return nil, core.Err(http.StatusUnprocessableEntity, "out_of_range", "vitals."+s.name)
			}
			out[s.name] = iv
		} else {
			var f float64
			if err := json.Unmarshal(raw, &f); err != nil {
				return nil, core.Err(http.StatusUnprocessableEntity, "invalid_field", "vitals."+s.name+" must be a number")
			}
			if f < s.min || f > s.max {
				return nil, core.Err(http.StatusUnprocessableEntity, "out_of_range", "vitals."+s.name)
			}
			out[s.name] = f
		}
	}
	for k := range m {
		known := false
		for _, s := range vitalSpecs {
			if s.name == k {
				known = true
			}
		}
		if !known {
			return nil, core.Err(http.StatusUnprocessableEntity, "invalid_field", "unknown vital "+k)
		}
	}
	return out, nil
}

type triageRow struct {
	ID             string          `json:"id"`
	EncounterID    string          `json:"encounter_id"`
	Version        int             `json:"version"`
	Acuity         int             `json:"acuity"`
	ChiefComplaint string          `json:"chief_complaint"`
	Vitals         json.RawMessage `json:"vitals"`
	Zone           string          `json:"zone"`
	AuthorID       string          `json:"author_id"`
	CreatedAt      time.Time       `json:"created_at"`
}

const triageCols = "id, encounter_id, version, acuity, chief_complaint, vitals::text, zone, author_id, created_at"

func scanTriage(sc interface{ Scan(...any) error }) (*triageRow, error) {
	var t triageRow
	var v string
	if err := sc.Scan(&t.ID, &t.EncounterID, &t.Version, &t.Acuity, &t.ChiefComplaint, &v, &t.Zone, &t.AuthorID, &t.CreatedAt); err != nil {
		return nil, err
	}
	t.Vitals = json.RawMessage(v)
	return &t, nil
}

type triageIn struct {
	Acuity         json.RawMessage            `json:"acuity"`
	ChiefComplaint *string                    `json:"chief_complaint"`
	Vitals         map[string]json.RawMessage `json:"vitals"`
	Zone           string                     `json:"zone"`
}

func triageCreate(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	actor, _, err := core.RequireRole(r, "triage_nurse", "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in triageIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.Zone == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "zone"))
		return
	}
	if len(in.Acuity) == 0 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "acuity"))
		return
	}
	if strings.TrimSpace(string(in.Acuity)) == "\"\"" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "empty_field", "acuity"))
		return
	}
	var acuity int64
	if err := json.Unmarshal(in.Acuity, &acuity); err != nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "acuity must be an integer"))
		return
	}
	if acuity < 1 || acuity > 5 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "out_of_range", "acuity must be 1..5"))
		return
	}
	vitals, err := parseVitals(in.Vitals)
	if err != nil {
		core.Fail(w, err)
		return
	}
	complaint := ""
	if in.ChiefComplaint != nil {
		complaint = *in.ChiefComplaint
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	if err := core.CheckWritableZone(ctx, tx, encounter, in.Zone); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", "triage:"+encounter); err != nil {
		core.Fail(w, err)
		return
	}
	var next int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0)+1 FROM triage_versions WHERE encounter_id=$1", encounter).Scan(&next); err != nil {
		core.Fail(w, err)
		return
	}
	id := core.NewID("tri")
	vb := core.MustJSON(vitals)
	if _, err := tx.ExecContext(ctx, "INSERT INTO triage_versions(id, encounter_id, version, acuity, chief_complaint, vitals, zone, author_id, created_at) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8,now())",
		id, encounter, next, acuity, complaint, string(vb), in.Zone, actor); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "triage.versioned", encounter, map[string]any{"version": next, "acuity": acuity, "zone": in.Zone}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanTriage(app.DB.QueryRowContext(ctx, "SELECT "+triageCols+" FROM triage_versions WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, row)
}

func triageList(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	rows, err := app.DB.QueryContext(r.Context(), "SELECT "+triageCols+" FROM triage_versions WHERE encounter_id=$1 ORDER BY version ASC", encounter)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer rows.Close()
	items := []*triageRow{}
	for rows.Next() {
		row, err := scanTriage(rows)
		if err != nil {
			core.Fail(w, err)
			return
		}
		items = append(items, row)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"versions": items})
}

func triageCurrent(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanTriage(app.DB.QueryRowContext(r.Context(), "SELECT "+triageCols+" FROM triage_versions WHERE encounter_id=$1 ORDER BY version DESC LIMIT 1", encounter))
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "not_found", "no triage version for encounter"))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, row)
}

func latestWeight(ctx context.Context, q interface { QueryRowContext(context.Context, string, ...any) *sql.Row }, encounter string) (int, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT vitals::text FROM triage_versions WHERE encounter_id=$1 ORDER BY version DESC LIMIT 1", encounter).Scan(&raw)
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
	return int(f), nil
}

func triageWeight(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	kg, err := latestWeight(r.Context(), app.DB, encounter)
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"encounter_id": encounter, "weight_kg": kg})
}

type allergyRow struct {
	ID          string    `json:"id"`
	EncounterID string    `json:"encounter_id"`
	Version     int       `json:"version"`
	Substance   string    `json:"substance"`
	Reaction    string    `json:"reaction"`
	Status      string    `json:"status"`
	AuthorID    string    `json:"author_id"`
	CreatedAt   time.Time `json:"created_at"`
}

type allergyIn struct {
	Substance *string `json:"substance"`
	Reaction  *string `json:"reaction"`
	Status    *string `json:"status"`
}

func allergyCreate(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	actor, _, err := core.RequireRole(r, "triage_nurse", "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in allergyIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.Substance == nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "substance"))
		return
	}
	if strings.TrimSpace(*in.Substance) == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "empty_field", "substance"))
		return
	}
	if in.Reaction == nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "reaction"))
		return
	}
	if in.Status == nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "status"))
		return
	}
	if *in.Status != "active" && *in.Status != "refuted" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "status must be active or refuted"))
		return
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE encounter_id=$1", encounter).Scan(&exists); err != nil {
		core.Fail(w, err)
		return
	}
	if exists == 0 {
		core.Fail(w, core.Err(http.StatusNotFound, "encounter_not_found", encounter))
		return
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", "allergy:"+encounter); err != nil {
		core.Fail(w, err)
		return
	}
	var next int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0)+1 FROM allergy_versions WHERE encounter_id=$1", encounter).Scan(&next); err != nil {
		core.Fail(w, err)
		return
	}
	id := core.NewID("alg")
	if _, err := tx.ExecContext(ctx, "INSERT INTO allergy_versions(id, encounter_id, version, substance, reaction, status, author_id, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,now())",
		id, encounter, next, *in.Substance, *in.Reaction, *in.Status, actor); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "allergy.versioned", encounter, map[string]any{"version": next, "substance": *in.Substance, "status": *in.Status}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	var row allergyRow
	err = app.DB.QueryRowContext(ctx, "SELECT id, encounter_id, version, substance, reaction, status, author_id, created_at FROM allergy_versions WHERE id=$1", id).
		Scan(&row.ID, &row.EncounterID, &row.Version, &row.Substance, &row.Reaction, &row.Status, &row.AuthorID, &row.CreatedAt)
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, row)
}

func allergyList(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	rows, err := app.DB.QueryContext(r.Context(), "SELECT id, encounter_id, version, substance, reaction, status, author_id, created_at FROM allergy_versions WHERE encounter_id=$1 ORDER BY version ASC", encounter)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer rows.Close()
	items := []allergyRow{}
	for rows.Next() {
		var row allergyRow
		if err := rows.Scan(&row.ID, &row.EncounterID, &row.Version, &row.Substance, &row.Reaction, &row.Status, &row.AuthorID, &row.CreatedAt); err != nil {
			core.Fail(w, err)
			return
		}
		items = append(items, row)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"versions": items})
}

type clockRow struct {
	ID          string    `json:"id"`
	EncounterID string    `json:"encounter_id"`
	Kind        string    `json:"kind"`
	Ts          time.Time `json:"ts"`
	Seq         int       `json:"seq"`
	Supersedes  *string   `json:"supersedes"`
	AuthorID    string    `json:"author_id"`
	Reason      string    `json:"reason"`
	CreatedAt   time.Time `json:"created_at"`
}

const clockCols = "id, encounter_id, kind, ts, seq, supersedes, author_id, reason, created_at"

func scanClock(sc interface{ Scan(...any) error }) (*clockRow, error) {
	var c clockRow
	var sup, reason sql.NullString
	if err := sc.Scan(&c.ID, &c.EncounterID, &c.Kind, &c.Ts, &c.Seq, &sup, &c.AuthorID, &reason, &c.CreatedAt); err != nil {
		return nil, err
	}
	if sup.Valid {
		s := sup.String
		c.Supersedes = &s
	}
	c.Reason = reason.String
	return &c, nil
}

type clockIn struct {
	Kind        string `json:"kind"`
	Ts          string `json:"ts"`
	CorrectionOf string `json:"correction_of"`
	Reason      string `json:"reason"`
}

func clockCreate(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	actor, _, err := core.RequireRole(r, "triage_nurse", "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in clockIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.Kind == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "kind"))
		return
	}
	if in.Kind != "arrival" && in.Kind != "first_dose" && in.Kind != "room_entry" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "unknown clock kind"))
		return
	}
	if in.Ts == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "ts"))
		return
	}
	ts, err := core.ParseUTC(in.Ts)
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
	var encExists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE encounter_id=$1", encounter).Scan(&encExists); err != nil {
		core.Fail(w, err)
		return
	}
	if encExists == 0 {
		core.Fail(w, core.Err(http.StatusNotFound, "encounter_not_found", encounter))
		return
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", "clock:"+encounter); err != nil {
		core.Fail(w, err)
		return
	}
	var seq int
	var supersedes any
	if in.CorrectionOf == "" {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM clock_anchors WHERE encounter_id=$1 AND kind=$2", encounter, in.Kind).Scan(&count); err != nil {
			core.Fail(w, err)
			return
		}
		if count > 0 {
			core.Fail(w, core.Err(http.StatusConflict, "anchor_exists", "an anchor already exists; post a correction_of"))
			return
		}
		seq = 1
	} else {
		if strings.TrimSpace(in.Reason) == "" {
			core.Fail(w, core.Err(http.StatusUnprocessableEntity, "reason_required", "corrections require a reason"))
			return
		}
		var targetID, targetKind string
		var targetSeq int
		err := tx.QueryRowContext(ctx, "SELECT id, kind, seq FROM clock_anchors WHERE id=$1 AND encounter_id=$2 FOR UPDATE", in.CorrectionOf, encounter).Scan(&targetID, &targetKind, &targetSeq)
		if errors.Is(err, sql.ErrNoRows) {
			core.Fail(w, core.Err(http.StatusNotFound, "anchor_not_found", in.CorrectionOf))
			return
		}
		if err != nil {
			core.Fail(w, err)
			return
		}
		if targetKind != in.Kind {
			core.Fail(w, core.Err(http.StatusUnprocessableEntity, "kind_mismatch", "correction kind must match the anchor kind"))
			return
		}
		var children int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM clock_anchors WHERE supersedes=$1", targetID).Scan(&children); err != nil {
			core.Fail(w, err)
			return
		}
		if children > 0 {
			core.Fail(w, core.Err(http.StatusConflict, "stale_correction", "anchor has already been superseded"))
			return
		}
		seq = targetSeq + 1
		supersedes = targetID
	}
	id := core.NewID("clk")
	reason := in.Reason
	if _, err := tx.ExecContext(ctx, "INSERT INTO clock_anchors(id, encounter_id, kind, ts, seq, supersedes, author_id, reason, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now())",
		id, encounter, in.Kind, ts, seq, supersedes, actor, reason); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "clock.anchored", encounter, map[string]any{"kind": in.Kind, "seq": seq, "correction": in.CorrectionOf != ""}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanClock(app.DB.QueryRowContext(ctx, "SELECT "+clockCols+" FROM clock_anchors WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, row)
}

func clockList(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	rows, err := app.DB.QueryContext(ctx, "SELECT "+clockCols+" FROM clock_anchors WHERE encounter_id=$1 ORDER BY created_at ASC, id ASC", encounter)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer rows.Close()
	items := []*clockRow{}
	for rows.Next() {
		row, err := scanClock(rows)
		if err != nil {
			core.Fail(w, err)
			return
		}
		items = append(items, row)
	}
	current := map[string]any{"arrival": nil, "first_dose": nil, "room_entry": nil}
	for _, it := range items {
		if it.Supersedes == nil {
			var superseded int
			if err := app.DB.QueryRowContext(ctx, "SELECT count(*) FROM clock_anchors WHERE supersedes=$1", it.ID).Scan(&superseded); err != nil {
				core.Fail(w, err)
				return
			}
			if superseded == 0 {
				current[it.Kind] = it
			}
		}
	}
	// A corrected anchor is current only when nothing supersedes it, even though it has a supersedes pointer.
	for _, it := range items {
		if it.Supersedes != nil {
			var superseded int
			if err := app.DB.QueryRowContext(ctx, "SELECT count(*) FROM clock_anchors WHERE supersedes=$1", it.ID).Scan(&superseded); err != nil {
				core.Fail(w, err)
				return
			}
			if superseded == 0 {
				current[it.Kind] = it
			}
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "current": current})
}

type greenRow struct {
	ID           string    `json:"id"`
	EncounterID  string    `json:"encounter_id"`
	DedupeKey    string    `json:"dedupe_key"`
	ActivatedAt  time.Time `json:"activated_at"`
	WindowMinutes int      `json:"window_minutes"`
	Source       string    `json:"source"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

type greenIn struct {
	DedupeKey   *string `json:"dedupe_key"`
	ActivatedAt string  `json:"activated_at"`
	Source      string  `json:"source"`
}

const greenCols = "id, encounter_id, dedupe_key, activated_at, window_minutes, source, created_by, created_at"

func scanGreen(sc interface{ Scan(...any) error }) (*greenRow, error) {
	var g greenRow
	if err := sc.Scan(&g.ID, &g.EncounterID, &g.DedupeKey, &g.ActivatedAt, &g.WindowMinutes, &g.Source, &g.CreatedBy, &g.CreatedAt); err != nil {
		return nil, err
	}
	return &g, nil
}

func greenActivate(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	actor, _, err := core.RequireRole(r, "triage_nurse", "physician", "nurse")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in greenIn
	if err := core.Decode(r, &in); err != nil {
		core.Fail(w, err)
		return
	}
	if in.DedupeKey == nil {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "dedupe_key"))
		return
	}
	if strings.TrimSpace(*in.DedupeKey) == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "empty_field", "dedupe_key"))
		return
	}
	if in.ActivatedAt == "" {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "missing_field", "activated_at"))
		return
	}
	at, err := core.ParseUTC(in.ActivatedAt)
	if err != nil {
		core.Fail(w, err)
		return
	}
	source := in.Source
	if source == "" {
		source = "triage"
	}
	ctx := r.Context()
	tx, err := app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	var encExists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM encounters WHERE encounter_id=$1", encounter).Scan(&encExists); err != nil {
		core.Fail(w, err)
		return
	}
	if encExists == 0 {
		core.Fail(w, core.Err(http.StatusNotFound, "encounter_not_found", encounter))
		return
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", "green:"+encounter); err != nil {
		core.Fail(w, err)
		return
	}
	var exID, exEnc string
	err = tx.QueryRowContext(ctx, "SELECT id, encounter_id FROM green_activations WHERE dedupe_key=$1 FOR UPDATE", *in.DedupeKey).Scan(&exID, &exEnc)
	if err == nil {
		if exEnc != encounter {
			core.Fail(w, core.Err(http.StatusConflict, "dedupe_key_reuse", "dedupe_key belongs to another encounter"))
			return
		}
		row, err := scanGreen(tx.QueryRowContext(ctx, "SELECT "+greenCols+" FROM green_activations WHERE id=$1", exID))
		if err != nil {
			core.Fail(w, err)
			return
		}
		if err := tx.Commit(); err != nil {
			core.Fail(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"deduped": true, "activation": row})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, err)
		return
	}
	var conflictID string
	err = tx.QueryRowContext(ctx, "SELECT id FROM green_activations WHERE encounter_id=$1 AND abs(extract(epoch FROM (activated_at - $2::timestamptz))) < window_minutes * 60 ORDER BY activated_at ASC LIMIT 1", encounter, at).Scan(&conflictID)
	if err == nil {
		core.Fail(w, core.Err(http.StatusConflict, "window_conflict", "existing activation "+conflictID+" is inside the "+"30 minute window"))
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, err)
		return
	}
	id := core.NewID("grn")
	if _, err := tx.ExecContext(ctx, "INSERT INTO green_activations(id, encounter_id, dedupe_key, activated_at, window_minutes, source, created_by, created_at) VALUES ($1,$2,$3,$4,30,$5,$6,now())",
		id, encounter, *in.DedupeKey, at, source, actor); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "green.activated", encounter, map[string]any{"dedupe_key": *in.DedupeKey, "activated_at": at.Format(time.RFC3339)}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	row, err := scanGreen(app.DB.QueryRowContext(ctx, "SELECT "+greenCols+" FROM green_activations WHERE id=$1", id))
	if err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusCreated, map[string]any{"deduped": false, "activation": row})
}

func greenList(w http.ResponseWriter, r *http.Request, app *core.App, encounter string) {
	if _, err := core.ActorID(r); err != nil {
		core.Fail(w, err)
		return
	}
	rows, err := app.DB.QueryContext(r.Context(), "SELECT "+greenCols+" FROM green_activations WHERE encounter_id=$1 ORDER BY activated_at ASC", encounter)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer rows.Close()
	items := []*greenRow{}
	for rows.Next() {
		row, err := scanGreen(rows)
		if err != nil {
			core.Fail(w, err)
			return
		}
		items = append(items, row)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"activations": items})
}
