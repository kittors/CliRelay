package postgres

// menuOverridesSQL adds the values an admin gave a system menu, as JSON of the
// changed fields only. See identity.menuOverrides.
const menuOverridesSQL = `
ALTER TABLE menus ADD COLUMN IF NOT EXISTS overrides TEXT NOT NULL DEFAULT '{}';
`
