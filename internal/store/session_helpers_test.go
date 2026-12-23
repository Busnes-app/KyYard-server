package store

import "context"

// testSession is the connection session store tests dispatch commands to.
const testSession = "test-connection"

// abandonConnection hands every applying deployment of endpoint to one connection and ends
// that connection, as a socket that took them and then dropped would.
func abandonConnection(ctx context.Context, ts TenancyStore, endpoint string) (int64, error) {
	t := ts.(*tenancyStore)
	session := "connection-of-" + endpoint
	if _, err := t.store.db.ExecContext(ctx, t.store.rebind(`UPDATE deployments SET session_id=? WHERE endpoint_id=? AND state='applying' AND session_id=''`), session, endpoint); err != nil {
		return 0, err
	}
	return ts.AbandonDeployments(ctx, session)
}
