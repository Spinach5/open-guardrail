package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	runapp "github.com/alibaba/open-guardrail/internal/application/run"
)

// The caller holds the Scene lock. The existing scoped idempotency index orders
// fixed-width generations even when two checks have the same timestamp.
func (s *Runs) actionRunKey(ctx context.Context, tx *sql.Tx, scope runapp.Scope, digest string, now int64) (string, *runapp.PolicyRun, error) {
	prefix := runapp.ActionKeyPrefix + digest + "/"
	first := prefix + "00000000000000000000"
	row := tx.QueryRowContext(ctx, `SELECT run_id,request_digest,idempotency_key FROM guardrail_run
 WHERE workspace_id=(SELECT id FROM workspace WHERE workspace_id=$1)
 AND project_id=(SELECT id FROM project WHERE project_id=$2)
 AND idempotency_key >= $3 AND idempotency_key <= $4 ORDER BY idempotency_key DESC LIMIT 1`,
		scope.WorkspaceID, scope.ProjectID, first, prefix+"18446744073709551615")
	id, key, err := scanReplay(row, digest)
	if errors.Is(err, runapp.ErrNotFound) {
		return first, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	run, err := refreshPolicyRunTx(ctx, tx, s.driver, scope, id, now)
	if err != nil {
		return "", nil, err
	}
	if run.ActionValid(now) {
		return key, &run, nil
	}
	suffix, ok := strings.CutPrefix(key, prefix)
	generation, err := strconv.ParseUint(suffix, 10, 64)
	if !ok || len(suffix) != 20 || err != nil || generation == ^uint64(0) {
		return "", nil, runapp.ErrUnavailable
	}
	return fmt.Sprintf("%s%020d", prefix, generation+1), nil, nil
}
