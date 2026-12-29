package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
)

// App carries the shared database handle into every service handler.
type App struct {
	DB      *sql.DB
	Service string
}

func OpenDB() (*sql.DB, error) {
	dsn := os.Getenv("RESUS_PG_DSN")
	if dsn == "" {
		dsn = "postgres://resus@postgres:5432/resusledger?sslmode=disable"
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(48)
	db.SetMaxIdleConns(16)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, err
	}
	return db, nil
}

// OpenMySQL opens the frozen legacy MySQL fixture (read/write only by the migration worker).
func OpenMySQL() (*sql.DB, error) {
	dsn := os.Getenv("RESUS_MYSQL_DSN")
	if dsn == "" {
		dsn = "root:@tcp(mysql:3306)/legacy_resus?parseTime=true&loc=UTC&timeout=5s&readTimeout=10s"
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, err
	}
	return db, nil
}

// APIError is rendered as {"error": code, "detail": detail}.
type APIError struct {
	Status int
	Code   string
	Detail string
}

func (e *APIError) Error() string { return e.Code + ": " + e.Detail }

func Err(status int, code, detail string) *APIError {
	return &APIError{Status: status, Code: code, Detail: detail}
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func Fail(w http.ResponseWriter, err error) {
	var ae *APIError
	if errors.As(err, &ae) {
		WriteJSON(w, ae.Status, map[string]any{"error": ae.Code, "detail": ae.Detail})
		return
	}
	WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal", "detail": err.Error()})
}

func Decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Err(http.StatusBadRequest, "invalid_json", err.Error())
	}
	return nil
}

// ActorID requires gateway-injected identity headers on every domain call.
func ActorID(r *http.Request) (string, error) {
	id := strings.TrimSpace(r.Header.Get("X-Actor-Id"))
	role := strings.TrimSpace(r.Header.Get("X-Actor-Role"))
	if id == "" || role == "" {
		return "", Err(http.StatusUnauthorized, "unauthenticated", "X-Actor-Id and X-Actor-Role are required")
	}
	return id, nil
}

func Role(r *http.Request) string { return strings.TrimSpace(r.Header.Get("X-Actor-Role")) }

func RequireRole(r *http.Request, roles ...string) (string, string, error) {
	id, err := ActorID(r)
	if err != nil {
		return "", "", err
	}
	role := Role(r)
	for _, x := range roles {
		if x == role {
			return id, role, nil
		}
	}
	return id, role, Err(http.StatusForbidden, "forbidden_role", "role "+role+" is not allowed for this action")
}

// ParseUTC accepts only RFC3339 timestamps explicitly marked UTC with a trailing Z.
func ParseUTC(s string) (time.Time, error) {
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, Err(http.StatusUnprocessableEntity, "non_utc_timestamp", "timestamp must be UTC with a Z suffix")
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, Err(http.StatusUnprocessableEntity, "invalid_timestamp", err.Error())
	}
	return t.UTC(), nil
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return prefix + "-fallback"
	}
	return prefix + "-" + hex.EncodeToString(b)
}

func SHA256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func MustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return b
}

// CheckWritableZone enforces that records may only be written in the encounter current zone,
// and that the zone is not locked by an in-flight transfer.
func CheckWritableZone(ctx context.Context, tx *sql.Tx, encounterID, zone string) error {
	var current string
	err := tx.QueryRowContext(ctx, "SELECT current_zone FROM encounters WHERE encounter_id=$1", encounterID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return Err(http.StatusNotFound, "encounter_not_found", encounterID)
	}
	if err != nil {
		return err
	}
	if zone != current {
		return Err(http.StatusConflict, "zone_readonly", "records may only be written in the current zone")
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM transfers WHERE encounter_id=$1 AND status IN ('pending_from','pending_to')", encounterID).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return Err(http.StatusConflict, "zone_locked", "zone is locked during an active transfer")
	}
	return nil
}

// ---- append-only audit hash chain ----

type auditEvent struct {
	Seq      int64           `json:"seq"`
	At       string          `json:"at"`
	Actor    string          `json:"actor"`
	Action   string          `json:"action"`
	Entity   string          `json:"entity"`
	Detail   json.RawMessage `json:"detail"`
	PrevHash string          `json:"prev_hash"`
}

func auditHash(prev string, ev auditEvent) string {
	body := MustJSON(ev)
	return SHA256Hex([]byte(prev + "\n" + string(body)))
}

// Audit appends one event to the global chain inside the caller transaction.
func Audit(ctx context.Context, tx *sql.Tx, actor, action, entity string, detail any) error {
	at := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	detailBytes := MustJSON(detail)
	if len(detailBytes) == 0 || string(detailBytes) == "null" {
		detailBytes = []byte("{}")
	}
	var headSeq int64
	var headHash string
	if err := tx.QueryRowContext(ctx, "SELECT seq, hash FROM audit_head WHERE id=1 FOR UPDATE").Scan(&headSeq, &headHash); err != nil {
		return err
	}
	ev := auditEvent{Seq: headSeq + 1, At: at, Actor: actor, Action: action, Entity: entity, Detail: detailBytes, PrevHash: headHash}
	h := auditHash(headHash, ev)
	if _, err := tx.ExecContext(ctx, "INSERT INTO audit_log(seq, at, actor, action, entity, detail, prev_hash, hash) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
		ev.Seq, ev.At, ev.Actor, ev.Action, ev.Entity, string(ev.Detail), ev.PrevHash, h); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE audit_head SET seq=$1, hash=$2 WHERE id=1", ev.Seq, h)
	return err
}

// AuditJSON appends an audit event in its own transaction.
func AuditJSON(ctx context.Context, db *sql.DB, actor, action, entity string, detail any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := Audit(ctx, tx, actor, action, entity, detail); err != nil {
		return err
	}
	return tx.Commit()
}

type AuditResult struct {
	OK          bool  `json:"ok"`
	Count       int64 `json:"count"`
	FirstBadSeq int64 `json:"first_bad_seq"`
	Reason      string `json:"reason"`
}

// VerifyAudit recomputes the complete chain, including the sealed head pointer.
func VerifyAudit(ctx context.Context, db *sql.DB) (AuditResult, error) {
	res := AuditResult{OK: true}
	var headSeq int64
	var headHash string
	if err := db.QueryRowContext(ctx, "SELECT seq, hash FROM audit_head WHERE id=1").Scan(&headSeq, &headHash); err != nil {
		return res, err
	}
	rows, err := db.QueryContext(ctx, "SELECT seq, at, actor, action, entity, detail, prev_hash, hash FROM audit_log ORDER BY seq ASC")
	if err != nil {
		return res, err
	}
	defer rows.Close()
	prev := strings.Repeat("0", 64)
	var want int64 = 1
	var count int64
	for rows.Next() {
		var seq int64
		var at, actor, action, entity, detail, prevHash, hash string
		if err := rows.Scan(&seq, &at, &actor, &action, &entity, &detail, &prevHash, &hash); err != nil {
			return res, err
		}
		if seq != want {
			if res.OK {
				res.OK = false
				res.FirstBadSeq = want
				res.Reason = "seq_gap"
			}
			break
		}
		if prevHash != prev {
			if res.OK {
				res.OK = false
				res.FirstBadSeq = seq
				res.Reason = "prev_mismatch"
			}
			break
		}
		ev := auditEvent{Seq: seq, At: at, Actor: actor, Action: action, Entity: entity, Detail: json.RawMessage(detail), PrevHash: prevHash}
		if auditHash(prev, ev) != hash {
			if res.OK {
				res.OK = false
				res.FirstBadSeq = seq
				res.Reason = "hash_mismatch"
			}
			break
		}
		prev = hash
		want++
		count++
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	if res.OK && (count != headSeq || prev != headHash) {
		res.OK = false
		res.FirstBadSeq = count + 1
		res.Reason = "head_mismatch"
	}
	res.Count = count
	return res, nil
}

// Logf is a tiny stderr logger so services stay dependency-free.
func Logf(format string, args ...any) { log.Printf(format, args...) }

var _ = fmt.Sprintf
