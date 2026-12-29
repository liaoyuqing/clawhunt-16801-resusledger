package core

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
)

// StartRelay drains the transactional outbox to Kafka. It is only started by medsd.
func StartRelay(ctx context.Context, db *sql.DB, brokers string) {
	if strings.TrimSpace(brokers) == "" {
		brokers = os.Getenv("RESUS_KAFKA_BROKERS")
	}
	if strings.TrimSpace(brokers) == "" {
		brokers = "kafka:9092"
	}
	w := &kafka.Writer{
		Addr:                   kafka.TCP(strings.Split(brokers, ",")...),
		Topic:                  "resus.events",
		Balancer:               &kafka.Hash{},
		RequiredAcks:           kafka.RequireOne,
		BatchTimeout:           20 * time.Millisecond,
		WriteTimeout:           5 * time.Second,
		AllowAutoTopicCreation: true,
	}
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				drainOutbox(ctx, db, w)
			}
		}
	}()
}

func drainOutbox(ctx context.Context, db *sql.DB, w *kafka.Writer) {
	rows, err := db.QueryContext(ctx, "SELECT id, key, payload::text FROM outbox WHERE published_at IS NULL ORDER BY id ASC LIMIT 50")
	if err != nil {
		return
	}
	type item struct {
		id      int64
		key     string
		payload string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.key, &it.payload); err == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()
	for _, it := range items {
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		err := w.WriteMessages(pctx, kafka.Message{
			Key:   []byte(it.key),
			Value: []byte(it.payload),
			Headers: []kafka.Header{{Key: "outbox-id", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))}},
		})
		cancel()
		if err != nil {
			Logf("outbox relay publish failed for id=%d: %v", it.id, err)
			return
		}
		_, _ = db.ExecContext(ctx, "UPDATE outbox SET published_at=now() WHERE id=$1 AND published_at IS NULL", it.id)
	}
}
