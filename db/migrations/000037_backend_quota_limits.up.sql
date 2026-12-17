-- SPDX-License-Identifier: Apache-2.0

-- Each limit carries its own window: limits is a JSON array of
-- {"scope":"perUser"|"perTeam"|"total","team":"<alias, perTeam only>","calls":N,"period":"day"|"week"|"month"}.
ALTER TABLE backend_quotas ADD COLUMN limits JSONB NOT NULL DEFAULT '[]';

UPDATE backend_quotas SET limits =
    CASE WHEN per_user_calls_per_day > 0
         THEN jsonb_build_array(jsonb_build_object('scope', 'perUser', 'calls', per_user_calls_per_day, 'period', 'day'))
         ELSE '[]'::jsonb END
 || CASE WHEN total_calls_per_day > 0
         THEN jsonb_build_array(jsonb_build_object('scope', 'total', 'calls', total_calls_per_day, 'period', 'day'))
         ELSE '[]'::jsonb END;

ALTER TABLE backend_quotas DROP COLUMN per_user_calls_per_day, DROP COLUMN total_calls_per_day;
