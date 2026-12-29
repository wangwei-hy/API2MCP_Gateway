// v0.3 schema helpers shared by the new Ent schemas.
// Time defaults emit UTC so timestamptz columns are populated in UTC.

package schema

import "time"

// utcNow returns the current time in UTC for v0.3 schema defaults.
func utcNow() time.Time {
	return time.Now().UTC()
}
