ALTER TABLE plugins ADD COLUMN IF NOT EXISTS previous_package_digest text NOT NULL DEFAULT '';
