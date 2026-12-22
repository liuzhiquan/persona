-- Final notification receipt stored on the queued outbox row: the manager persists it before settling the card
-- ledger, so a retry settles locally even when the hub restarted and a receipt read is temporarily unavailable.
ALTER TABLE manager_outbox ADD COLUMN IF NOT EXISTS result text NOT NULL DEFAULT '';
