-- Who created an external watch rule. The owner's rules are the default; a rule a non-owner
-- (a private-DM visitor's conversation or an Agent in a visitor tree, #34993) creates keeps the
-- same mark so a wake opens a conversation in that visitor tree instead of an unmarked owner one.
-- creator_dm_visitor is the #34993 visitor-tree root the woken conversation is noted with
-- (convOrigin.dm / StartParams.DMVisitor); empty for the owner and for a non-DM non-owner.
ALTER TABLE assistant_external_watches
    ADD COLUMN creator_visitor boolean NOT NULL DEFAULT false,
    ADD COLUMN creator_dm_visitor text NOT NULL DEFAULT '';
