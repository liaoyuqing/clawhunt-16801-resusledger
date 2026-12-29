package cutover

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"resusledger/internal/core"
)

type migrationState struct {
	PatientCursor      string  `json:"patient_cursor"`
	EncounterCursor    string  `json:"encounter_cursor"`
	PatientsMigrated   int     `json:"patients_migrated"`
	EncountersMigrated int     `json:"encounters_migrated"`
	Completed          bool    `json:"completed"`
	LastReconcileOK    bool    `json:"last_reconcile_ok"`
	LastReconcileAt    *string `json:"last_reconcile_at"`
	Cutover            bool    `json:"cutover"`
}

func loadState(ctx context.Context, tx *sql.Tx) (*migrationState, error) {
	var st migrationState
	var lastAt sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT patient_cursor, encounter_cursor, patients_migrated, encounters_migrated, completed, last_reconcile_ok, last_reconcile_at, cutover FROM migration_state WHERE id=1 FOR UPDATE").
		Scan(&st.PatientCursor, &st.EncounterCursor, &st.PatientsMigrated, &st.EncountersMigrated, &st.Completed, &st.LastReconcileOK, &lastAt, &st.Cutover)
	if err != nil {
		return nil, err
	}
	st.LastReconcileAt = ns(lastAt)
	return &st, nil
}

func patientHash(id, name, dob, sex, mrn string, rev int) string {
	return core.SHA256Hex([]byte(strings.Join([]string{id, name, dob, sex, mrn, strconv.Itoa(rev)}, "\x1f")))
}

func encounterHash(id, patient, arrivalUTC, zone string, acuity int, note string, rev int) string {
	return core.SHA256Hex([]byte(strings.Join([]string{id, patient, arrivalUTC, zone, strconv.Itoa(acuity), note, strconv.Itoa(rev)}, "\x1f")))
}

type runIn struct {
	Batch int `json:"batch"`
}

func (s *cutoverSvc) migrationRun(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "admin", "migration_officer")
	if err != nil {
		core.Fail(w, err)
		return
	}
	var in runIn
	if r.ContentLength != 0 {
		if err := core.Decode(r, &in); err != nil {
			core.Fail(w, err)
			return
		}
	}
	if in.Batch == 0 {
		in.Batch = 100
	}
	if in.Batch < 1 || in.Batch > 500 {
		core.Fail(w, core.Err(http.StatusUnprocessableEntity, "invalid_field", "batch must be 1..500"))
		return
	}
	ldb, err := s.lidb()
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
	st, err := loadState(ctx, tx)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if st.Cutover {
		core.Fail(w, core.Err(http.StatusConflict, "cutover_applied", "legacy database is frozen after cutover"))
		return
	}
	// ---- patients ----
	type lpatient struct {
		id, name, dob, sex, mrn string
		rev                      int
	}
	var patients []lpatient
	prows, err := ldb.QueryContext(ctx, "SELECT patient_id, name, dob, sex, mrn, revision FROM patients_legacy WHERE patient_id > ? ORDER BY patient_id LIMIT ?", st.PatientCursor, in.Batch)
	if err != nil {
		core.Fail(w, err)
		return
	}
	for prows.Next() {
		var p lpatient
		var dob time.Time
		if err := prows.Scan(&p.id, &p.name, &dob, &p.sex, &p.mrn, &p.rev); err != nil {
			_ = prows.Close()
			core.Fail(w, err)
			return
		}
		p.dob = dob.UTC().Format("2006-01-02")
		patients = append(patients, p)
	}
	_ = prows.Close()
	for _, p := range patients {
		h := patientHash(p.id, p.name, p.dob, p.sex, p.mrn, p.rev)
		if _, err := tx.ExecContext(ctx, "INSERT INTO migrated_patients(patient_id, name, dob, sex, mrn, revision, hash, migrated_at) VALUES ($1,$2,$3::date,$4,$5,$6,$7,now()) ON CONFLICT (patient_id) DO UPDATE SET name=EXCLUDED.name, dob=EXCLUDED.dob, sex=EXCLUDED.sex, mrn=EXCLUDED.mrn, revision=EXCLUDED.revision, hash=EXCLUDED.hash, migrated_at=now()",
			p.id, p.name, p.dob, p.sex, p.mrn, p.rev, h); err != nil {
			core.Fail(w, err)
			return
		}
		st.PatientCursor = p.id
	}
	// ---- encounters ----
	type lenc struct {
		id, patient string
		arrival     time.Time
		zone, note  string
		acuity, rev int
	}
	var encs []lenc
	erows, err := ldb.QueryContext(ctx, "SELECT enc_id, patient_id, arrival_ts, zone, acuity, note, revision FROM encounters_legacy WHERE enc_id > ? ORDER BY enc_id LIMIT ?", st.EncounterCursor, in.Batch)
	if err != nil {
		core.Fail(w, err)
		return
	}
	for erows.Next() {
		var e lenc
		if err := erows.Scan(&e.id, &e.patient, &e.arrival, &e.zone, &e.acuity, &e.note, &e.rev); err != nil {
			_ = erows.Close()
			core.Fail(w, err)
			return
		}
		encs = append(encs, e)
	}
	_ = erows.Close()
	for _, e := range encs {
		h := encounterHash(e.id, e.patient, e.arrival.UTC().Format("2006-01-02T15:04:05Z"), e.zone, e.acuity, e.note, e.rev)
		if _, err := tx.ExecContext(ctx, "INSERT INTO migrated_encounters(enc_id, patient_id, arrival_ts, zone, acuity, note, revision, hash, migrated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now()) ON CONFLICT (enc_id) DO UPDATE SET patient_id=EXCLUDED.patient_id, arrival_ts=EXCLUDED.arrival_ts, zone=EXCLUDED.zone, acuity=EXCLUDED.acuity, note=EXCLUDED.note, revision=EXCLUDED.revision, hash=EXCLUDED.hash, migrated_at=now()",
			e.id, e.patient, e.arrival.UTC(), e.zone, e.acuity, e.note, e.rev, h); err != nil {
			core.Fail(w, err)
			return
		}
		st.EncounterCursor = e.id
	}
	patientDone := len(patients) < in.Batch
	encDone := len(encs) < in.Batch
	st.Completed = patientDone && encDone
	st.LastReconcileOK = false
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM migrated_patients").Scan(&st.PatientsMigrated); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM migrated_encounters").Scan(&st.EncountersMigrated); err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE migration_state SET patient_cursor=$1, encounter_cursor=$2, patients_migrated=$3, encounters_migrated=$4, completed=$5, last_reconcile_ok=false WHERE id=1",
		st.PatientCursor, st.EncounterCursor, st.PatientsMigrated, st.EncountersMigrated, st.Completed); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "migration.run", "legacy", map[string]any{"batch": in.Batch, "patients_scanned": len(patients), "encounters_scanned": len(encs), "completed": st.Completed}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"state": st, "patients_scanned": len(patients), "encounters_scanned": len(encs)})
}

type reconResult struct {
	OK         bool           `json:"ok"`
	Counts     map[string]int `json:"counts"`
	Missing    []string       `json:"missing"`
	Extra      []string       `json:"extra"`
	Mismatched []string       `json:"mismatched"`
}

func diffHashes(src, dst map[string]string) (missing, extra, mismatched []string) {
	missing = []string{}
	extra = []string{}
	mismatched = []string{}
	for k, v := range src {
		dv, ok := dst[k]
		if !ok {
			missing = append(missing, k)
		} else if dv != v {
			mismatched = append(mismatched, k)
		}
	}
	for k := range dst {
		if _, ok := src[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	sort.Strings(mismatched)
	return
}

func (s *cutoverSvc) computeReconcile(ctx context.Context, tx *sql.Tx) (reconResult, error) {
	res := reconResult{Counts: map[string]int{}}
	ldb, err := s.lidb()
	if err != nil {
		return res, err
	}
	srcP := map[string]string{}
	rows, err := ldb.QueryContext(ctx, "SELECT patient_id, name, dob, sex, mrn, revision FROM patients_legacy ORDER BY patient_id")
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id, name, sex, mrn string
		var dob time.Time
		var rev int
		if err := rows.Scan(&id, &name, &dob, &sex, &mrn, &rev); err != nil {
			_ = rows.Close()
			return res, err
		}
		srcP[id] = patientHash(id, name, dob.UTC().Format("2006-01-02"), sex, mrn, rev)
	}
	_ = rows.Close()
	srcE := map[string]string{}
	erows, err := ldb.QueryContext(ctx, "SELECT enc_id, patient_id, arrival_ts, zone, acuity, note, revision FROM encounters_legacy ORDER BY enc_id")
	if err != nil {
		return res, err
	}
	for erows.Next() {
		var id, patient, zone, note string
		var arrival time.Time
		var acuity, rev int
		if err := erows.Scan(&id, &patient, &arrival, &zone, &acuity, &note, &rev); err != nil {
			_ = erows.Close()
			return res, err
		}
		srcE[id] = encounterHash(id, patient, arrival.UTC().Format("2006-01-02T15:04:05Z"), zone, acuity, note, rev)
	}
	_ = erows.Close()
	dstP := map[string]string{}
	prows, err := tx.QueryContext(ctx, "SELECT patient_id, name, dob::text, sex, mrn, revision FROM migrated_patients")
	if err != nil {
		return res, err
	}
	for prows.Next() {
		var id, name, dob, sex, mrn string
		var rev int
		if err := prows.Scan(&id, &name, &dob, &sex, &mrn, &rev); err != nil {
			_ = prows.Close()
			return res, err
		}
		dstP[id] = patientHash(id, name, dob, sex, mrn, rev)
	}
	_ = prows.Close()
	dstE := map[string]string{}
	derows, err := tx.QueryContext(ctx, "SELECT enc_id, patient_id, arrival_ts, zone, acuity, note, revision FROM migrated_encounters")
	if err != nil {
		return res, err
	}
	for derows.Next() {
		var id, patient, zone, note string
		var arrival time.Time
		var acuity, rev int
		if err := derows.Scan(&id, &patient, &arrival, &zone, &acuity, &note, &rev); err != nil {
			_ = derows.Close()
			return res, err
		}
		dstE[id] = encounterHash(id, patient, arrival.UTC().Format("2006-01-02T15:04:05Z"), zone, acuity, note, rev)
	}
	_ = derows.Close()
	pMissing, pExtra, pMismatch := diffHashes(srcP, dstP)
	eMissing, eExtra, eMismatch := diffHashes(srcE, dstE)
	res.Missing = append(pMissing, eMissing...)
	res.Extra = append(pExtra, eExtra...)
	res.Mismatched = append(pMismatch, eMismatch...)
	res.Missing = dedupeSort(res.Missing)
	res.Extra = dedupeSort(res.Extra)
	res.Mismatched = dedupeSort(res.Mismatched)
	res.Counts["source_patients"] = len(srcP)
	res.Counts["target_patients"] = len(dstP)
	res.Counts["source_encounters"] = len(srcE)
	res.Counts["target_encounters"] = len(dstE)
	res.OK = len(res.Missing) == 0 && len(res.Extra) == 0 && len(res.Mismatched) == 0 &&
		len(srcP) == len(dstP) && len(srcE) == len(dstE)
	return res, nil
}

func dedupeSort(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func (s *cutoverSvc) persistReconcile(ctx context.Context, tx *sql.Tx, actor string, res reconResult) error {
	at := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err := tx.ExecContext(ctx, "INSERT INTO reconcile_runs(at, ok, detail) VALUES ($1,$2,$3::jsonb)", at, res.OK, string(core.MustJSON(res))); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE migration_state SET last_reconcile_ok=$1, last_reconcile_at=$2 WHERE id=1", res.OK, at); err != nil {
		return err
	}
	return core.Audit(ctx, tx, actor, "migration.reconcile", "legacy", map[string]any{"ok": res.OK, "missing": len(res.Missing), "extra": len(res.Extra), "mismatched": len(res.Mismatched)})
}

func (s *cutoverSvc) migrationReconcile(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "admin", "migration_officer")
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
	res, err := s.computeReconcile(ctx, tx)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if err := s.persistReconcile(ctx, tx, actor, res); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, res)
}

func (s *cutoverSvc) cutoverApply(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "admin", "migration_officer")
	if err != nil {
		core.Fail(w, err)
		return
	}
	ldb, err := s.lidb()
	if err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	// Phase 1: required fresh reconciliation (persisted even when it fails the gate).
	tx1, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	st, err := loadState(ctx, tx1)
	if err != nil {
		_ = tx1.Rollback()
		core.Fail(w, err)
		return
	}
	if st.Cutover {
		_ = tx1.Rollback()
		core.Fail(w, core.Err(http.StatusConflict, "already_cutover", "cutover is already applied"))
		return
	}
	if !st.Completed {
		_ = tx1.Rollback()
		core.Fail(w, core.Err(http.StatusConflict, "migration_incomplete", "migration cursor has not reached the end of both legacy tables"))
		return
	}
	res, err := s.computeReconcile(ctx, tx1)
	if err != nil {
		_ = tx1.Rollback()
		core.Fail(w, err)
		return
	}
	if err := s.persistReconcile(ctx, tx1, actor, res); err != nil {
		_ = tx1.Rollback()
		core.Fail(w, err)
		return
	}
	if err := tx1.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	if !res.OK {
		core.WriteJSON(w, http.StatusConflict, map[string]any{"error": "reconcile_failed", "detail": "per-key reconciliation mismatch blocks cutover", "reconcile": res})
		return
	}
	// Phase 2: freeze legacy MySQL, then flip the durable cutover flag.
	if _, err := ldb.ExecContext(ctx, "SET GLOBAL read_only=ON"); err != nil {
		core.Fail(w, core.Err(http.StatusServiceUnavailable, "read_only_failed", err.Error()))
		return
	}
	if _, err := ldb.ExecContext(ctx, "SET GLOBAL super_read_only=ON"); err != nil {
		core.Fail(w, core.Err(http.StatusServiceUnavailable, "read_only_failed", err.Error()))
		return
	}
	tx2, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx2.Rollback()
	st2, err := loadState(ctx, tx2)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx2.ExecContext(ctx, "UPDATE migration_state SET cutover=true WHERE id=1"); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx2, actor, "cutover.applied", "legacy", map[string]any{"patients": res.Counts["target_patients"], "encounters": res.Counts["target_encounters"]}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx2.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	_ = st2
	st2.Cutover = true
	core.WriteJSON(w, http.StatusOK, map[string]any{"cutover": true, "reconcile": res, "state": st2})
}

func (s *cutoverSvc) cutoverRollback(w http.ResponseWriter, r *http.Request) {
	actor, _, err := core.RequireRole(r, "admin", "migration_officer")
	if err != nil {
		core.Fail(w, err)
		return
	}
	ldb, err := s.lidb()
	if err != nil {
		core.Fail(w, err)
		return
	}
	ctx := r.Context()
	if _, err := ldb.ExecContext(ctx, "SET GLOBAL super_read_only=OFF"); err != nil {
		core.Fail(w, core.Err(http.StatusServiceUnavailable, "read_only_release_failed", err.Error()))
		return
	}
	if _, err := ldb.ExecContext(ctx, "SET GLOBAL read_only=OFF"); err != nil {
		core.Fail(w, core.Err(http.StatusServiceUnavailable, "read_only_release_failed", err.Error()))
		return
	}
	tx, err := s.app.DB.BeginTx(ctx, nil)
	if err != nil {
		core.Fail(w, err)
		return
	}
	defer tx.Rollback()
	st, err := loadState(ctx, tx)
	if err != nil {
		core.Fail(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "UPDATE migration_state SET cutover=false, last_reconcile_ok=false WHERE id=1"); err != nil {
		core.Fail(w, err)
		return
	}
	if err := core.Audit(ctx, tx, actor, "cutover.rolled_back", "legacy", map[string]any{"previous_cutover": st.Cutover}); err != nil {
		core.Fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		core.Fail(w, err)
		return
	}
	st.Cutover = false
	st.LastReconcileOK = false
	core.WriteJSON(w, http.StatusOK, map[string]any{"cutover": false, "state": st})
}

func (s *cutoverSvc) migrationState(w http.ResponseWriter, r *http.Request) {
	if _, _, err := core.RequireRole(r, "admin", "migration_officer", "auditor"); err != nil {
		core.Fail(w, err)
		return
	}
	var st migrationState
	var lastAt sql.NullString
	err := s.app.DB.QueryRowContext(r.Context(), "SELECT patient_cursor, encounter_cursor, patients_migrated, encounters_migrated, completed, last_reconcile_ok, last_reconcile_at, cutover FROM migration_state WHERE id=1").
		Scan(&st.PatientCursor, &st.EncounterCursor, &st.PatientsMigrated, &st.EncountersMigrated, &st.Completed, &st.LastReconcileOK, &lastAt, &st.Cutover)
	if errors.Is(err, sql.ErrNoRows) {
		core.Fail(w, core.Err(http.StatusNotFound, "state_missing", "migration state row is missing"))
		return
	}
	if err != nil {
		core.Fail(w, err)
		return
	}
	st.LastReconcileAt = ns(lastAt)
	core.WriteJSON(w, http.StatusOK, st)
}
