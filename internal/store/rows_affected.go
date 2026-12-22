package store

import "database/sql"

// rowsAffected reads a result's row count; a variable so tests can make the read fail.
var rowsAffected = sql.Result.RowsAffected

// requireRow is nil when a single-row write changed its row and refusal when it changed none.
// A count that cannot be read is neither: that error is returned as it is, so an outage is never
// answered or audited as a refusal.
func requireRow(res sql.Result, refusal error) error {
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n != 1 {
		return refusal
	}
	return nil
}
