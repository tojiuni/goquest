// cmd/backfill-requester: one-off command that writes the SpiceDB `requester`
// relation for project-scoped tickets that lack it.
//
// Background: a ticket created without a project never got the requester
// relation at create time, so a later project move left the requester unable to
// manage it. EnsureTicketRequester (TOUCH) repairs that per ticket; this command
// applies it to existing rows.
//
// Usage:
//
//	backfill-requester           dry-run (default): reads Postgres only, prints counts
//	backfill-requester --apply   writes the requester relation via SpiceDB (TOUCH)
//
// --apply is the only write path. Dry-run never contacts SpiceDB, so it does not
// need SPICEDB_ENDPOINT. Output contains counts and error classes only: no ticket
// ids, user ids, or titles, and no connection strings or tokens.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tojiuni/goquest/internal/config"
	"github.com/tojiuni/goquest/internal/spicedb"
)

// candidateSQL selects project-scoped tickets. Tickets with an empty requester
// have nothing to write (EnsureTicketRequester is a no-op), so they are excluded
// here and counted separately for the report.
const candidateSQL = `
	SELECT id, requester_id
	FROM tickets
	WHERE project_id IS NOT NULL AND requester_id <> ''
	ORDER BY id`

const skippedSQL = `
	SELECT count(*)
	FROM tickets
	WHERE project_id IS NOT NULL AND requester_id = ''`

type candidate struct {
	id          uuid.UUID
	requesterID string
}

func main() {
	apply := flag.Bool("apply", false, "write requester relations to SpiceDB (default: dry-run, read-only)")
	flag.Parse()
	if flag.NArg() > 0 {
		log.Fatalf("unexpected arguments; usage: backfill-requester [--apply]")
	}

	if err := run(context.Background(), *apply); err != nil {
		log.Fatalf("backfill-requester: %v", err)
	}
}

func run(ctx context.Context, apply bool) error {
	cfg := config.Load()

	pool, err := pgxpool.New(ctx, cfg.PostgresDSN())
	if err != nil {
		return fmt.Errorf("pgxpool.New: %s", errClass(err))
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("postgres ping: %s", errClass(err))
	}

	cands, err := loadCandidates(ctx, pool)
	if err != nil {
		return err
	}
	var skipped int
	if err := pool.QueryRow(ctx, skippedSQL).Scan(&skipped); err != nil {
		return fmt.Errorf("count skipped tickets: %s", errClass(err))
	}

	mode := "dry-run"
	if apply {
		mode = "apply"
	}
	log.Printf("mode=%s candidates=%d skipped_empty_requester=%d", mode, len(cands), skipped)

	if !apply {
		log.Printf("dry-run: no writes performed. Re-run with --apply to write %d requester relations", len(cands))
		return nil
	}

	// SpiceDB must be explicitly configured; never fall back to localhost in a pod.
	if os.Getenv("SPICEDB_ENDPOINT") == "" {
		return errors.New("SPICEDB_ENDPOINT is not set; cannot apply")
	}
	client, err := spicedb.NewClient(cfg.SpiceDBEndpoint, cfg.SpiceDBToken, cfg.SpiceDBInsecure)
	if err != nil {
		return fmt.Errorf("spicedb.NewClient: %s", errClass(err))
	}
	w := client.Writer()

	var written, failed int
	for _, c := range cands {
		if err := w.EnsureTicketRequester(ctx, c.id, c.requesterID); err != nil {
			// Per-row detail is deliberately omitted; the error class is enough
			// to tell transient from configuration failures in the Job log.
			failed++
			log.Printf("ERR EnsureTicketRequester: %s", errClass(err))
			continue
		}
		written++
	}
	log.Printf("apply complete: written=%d failed=%d", written, failed)
	if failed > 0 {
		return fmt.Errorf("%d relation writes failed; re-run --apply (TOUCH is idempotent)", failed)
	}
	return nil
}

func loadCandidates(ctx context.Context, pool *pgxpool.Pool) ([]candidate, error) {
	rows, err := pool.Query(ctx, candidateSQL)
	if err != nil {
		return nil, fmt.Errorf("query candidates: %s", errClass(err))
	}
	defer rows.Close()

	var out []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.requesterID); err != nil {
			return nil, fmt.Errorf("scan candidate: %s", errClass(err))
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows candidates: %s", errClass(err))
	}
	return out, nil
}

// errClass reduces an error to its type, so a log line never carries a DSN,
// token, or user data that some driver errors embed.
func errClass(err error) string {
	return fmt.Sprintf("%T", err)
}
