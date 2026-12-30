-- One change can accept several rules of the hardening now. The undo of an older run names
-- one, as a text instead of a list.
UPDATE runs SET undo = json_remove(
    json_set(undo, '$.accept_hardening.rule_ids', json_array(undo ->> '$.accept_hardening.rule_id')),
    '$.accept_hardening.rule_id'
)
WHERE undo LIKE '{"accept_hardening"%"rule_id"%';
