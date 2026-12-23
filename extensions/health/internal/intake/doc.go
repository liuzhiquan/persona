// Package intake implements the Health intake area: water and protein entries,
// ordered home items, water reminders and the explicit legacy-water conversion.
//
// The package owns its business types and depends only on healthapi, the public
// extension SDK and the standard library. Persistence, notification delivery and
// access to the stopped legacy extension are ports supplied by integration.
// Nothing here reads another extension's storage or starts a host capability
// that the manifest has not declared.
//
//persona:layer application
package intake
