// Package history serves the owner's read-only Health history while the Health module is off, omitted or
// uninstalled. It reads the manager's existing records through narrow read interfaces, never starts the module and
// exposes no operation that writes, acknowledges, schedules or uploads Health data. Intake and strength are full
// credential reads; raw samples additionally accept the archive's scoped readers.
//
//persona:layer application
package history
