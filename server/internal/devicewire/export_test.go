package devicewire

// ValidBuild exposes validBuild to the external test package, which may import internal/update: an internal test that
// imports it closes the cycle devicewire → update → assistantwire → devicewire.
var ValidBuild = validBuild
