-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE skills DROP COLUMN description;
ALTER TABLE plugins DROP COLUMN description;
ALTER TABLE prompts DROP COLUMN description;
ALTER TABLE instructions DROP COLUMN description;
ALTER TABLE artifacts DROP COLUMN description;
ALTER TABLE marketplaces DROP COLUMN description;
ALTER TABLE skill_marketplaces DROP COLUMN description;
