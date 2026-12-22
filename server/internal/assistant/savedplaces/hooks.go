package savedplaces

// The saved places' remaining test hook (#7891): what only the root's tests take of the component, because that test
// still runs the routes and tools through the whole Service. It goes when the last root test that uses it moves into
// this package (docs/server/architecture.md "The assistant root package"). The component's own code and tests keep
// their unexported names; a hook production code could name by accident can never be deleted.

// MaxPlacesForTest is how many places the user may keep, for the root's test that fills them and then has save_place
// refuse one more.
const MaxPlacesForTest = placesMax
