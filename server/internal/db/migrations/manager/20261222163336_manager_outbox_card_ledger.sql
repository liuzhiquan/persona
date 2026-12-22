-- Card-ledger identity of a queued push, stored in the same row and transaction as its outbox item so enqueue,
-- capacity eviction and settlement metadata stay consistent across write failures and concurrent replays.
ALTER TABLE manager_outbox
    ADD COLUMN IF NOT EXISTS card_source text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS card_owner  text NOT NULL DEFAULT '';
