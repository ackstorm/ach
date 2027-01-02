-- SPDX-License-Identifier: Apache-2.0

-- spec.description of each content object and marketplace, for the catalog.
ALTER TABLE skills ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE plugins ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE prompts ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE instructions ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE artifacts ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE marketplaces ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE skill_marketplaces ADD COLUMN description text NOT NULL DEFAULT '';
