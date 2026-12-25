//go:build journeys

package journeys

import (
	"errors"
	"os"
	"testing"
)

// requiredEnv, when set, makes the tests fail where they would be skipped.
const requiredEnv = "YT2AORG_JOURNEYS_REQUIRED"

// refuseHiddenSkip fails when the journeys must not be skipped, or when nobody
// would notice: without -v Go prints only "ok" for a package whose tests were
// all skipped. The reason says what this machine lacks.
func refuseHiddenSkip(reason string) error {
	switch {
	case os.Getenv(requiredEnv) != "":
		return errors.New("no journey can run here: " + reason)
	case !testing.Verbose():
		return errors.New("no journey can run here: " + reason + ". Add -v to skip them instead")
	}
	return nil
}
