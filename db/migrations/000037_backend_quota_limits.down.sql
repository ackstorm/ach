-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE backend_quotas
    ADD COLUMN per_user_calls_per_day BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN total_calls_per_day    BIGINT NOT NULL DEFAULT 0;

UPDATE backend_quotas SET
    per_user_calls_per_day = COALESCE((SELECT (l->>'calls')::bigint FROM jsonb_array_elements(limits) l WHERE l->>'scope' = 'perUser' AND l->>'period' = 'day'), 0),
    total_calls_per_day    = COALESCE((SELECT (l->>'calls')::bigint FROM jsonb_array_elements(limits) l WHERE l->>'scope' = 'total' AND l->>'period' = 'day'), 0);

ALTER TABLE backend_quotas DROP COLUMN limits;
