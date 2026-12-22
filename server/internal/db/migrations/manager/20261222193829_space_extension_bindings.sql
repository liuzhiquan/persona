-- Immutable installation binding of an isolated space created from an extension-contributed track kind. Both values
-- are host-derived: bound_extension is the registry's public id and bound_installation is its stable storage key plus
-- installation generation in microseconds (db.ExtensionInstallationScope). Empty values are legacy/unbound tracks and
-- never authorize extension space tools or extension-origin session actions. There is deliberately no foreign key to
-- plugins: uninstalling retains the space and its history, and a same-name reinstallation must not inherit this row.
ALTER TABLE assistant_tracks
    ADD COLUMN IF NOT EXISTS bound_extension text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS bound_installation text NOT NULL DEFAULT '';
