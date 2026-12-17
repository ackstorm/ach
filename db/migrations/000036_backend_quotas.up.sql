-- SPDX-License-Identifier: Apache-2.0

-- One row per BackendQuota CR, written by the operator; the forwarder's quota
-- cache reads it (NOTIFY ach_backend_quotas_changed). A limit of 0 means none.
CREATE TABLE backend_quotas (
    namespace              TEXT        NOT NULL,
    name                   TEXT        NOT NULL,
    target_kind            TEXT        NOT NULL CHECK (target_kind IN ('MCPServer','A2AAgent')),
    target_name            TEXT        NOT NULL,
    models                 TEXT[]      NOT NULL DEFAULT '{}',
    per_user_calls_per_day BIGINT      NOT NULL DEFAULT 0,
    total_calls_per_day    BIGINT      NOT NULL DEFAULT 0,
    observed_generation    BIGINT      NOT NULL DEFAULT 0,
    resource_version       TEXT        NOT NULL,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace, name)
);
