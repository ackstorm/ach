-- SPDX-License-Identifier: Apache-2.0

-- true: ACH revoked the row to mint its successor (idle, past its cap, or its
-- LiteLLM key gone). false on a revoked row: somebody revoked the person.
ALTER TABLE personal_keys ADD COLUMN IF NOT EXISTS replaced BOOLEAN NOT NULL DEFAULT false;
