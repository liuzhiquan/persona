-- Durable proof that this installed generation continues a real, previously persisted built-in installation and
-- may keep using that installation's legacy global data. BuiltinPredecessor alone also marks an explicit handoff
-- from an in-memory built-in shell that had no stored row; such a first installation starts with isolated state.
-- Rows from older managers have no verifiable proof and stay isolated until the owner explicitly reconnects them.
ALTER TABLE plugins ADD COLUMN legacy_data_owner boolean NOT NULL DEFAULT false;
