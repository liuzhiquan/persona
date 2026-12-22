// Package integration_test drives conversation relay rows through a manager over Postgres.
//
//persona:layer testkit
package integration_test

import (
	"os"
	"testing"

	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }
