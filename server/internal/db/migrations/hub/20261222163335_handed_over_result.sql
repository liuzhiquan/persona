-- The final notification receipt for an item already handed over: a manager that did not hear the answer (or could not
-- commit its local settlement yet) replays the same item after a hub restart and receives this same terminal outcome.
ALTER TABLE handed_over ADD COLUMN IF NOT EXISTS result text NOT NULL DEFAULT '';
