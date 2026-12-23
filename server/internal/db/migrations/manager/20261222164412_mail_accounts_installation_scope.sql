-- Mail accounts of one fresh marketplace installation. The legacy mail_accounts table stays global so an older
-- manager can still read it after a downgrade. installation_scope is the host-derived storage key and installation
-- time in microseconds; every read, insert, update and delete below is constrained by it. There is deliberately no
-- foreign key to plugins: uninstalling a package retains its mail data unless the owner purges it.
CREATE TABLE mail_accounts_scoped (
    installation_scope text NOT NULL CHECK (installation_scope <> ''),
    id                 text NOT NULL,
    email              text NOT NULL,
    data               jsonb NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    password_enc       text NOT NULL DEFAULT '',
    oauth_enc          text NOT NULL DEFAULT '',
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (installation_scope, id),
    UNIQUE (installation_scope, email)
);

-- The Outlook client setting of the same installations. Unlike the global settings row used by the built-in Mail
-- program, one installation can never read or replace another installation's value.
CREATE TABLE mail_client_settings_scoped (
    installation_scope text PRIMARY KEY CHECK (installation_scope <> ''),
    enc                text NOT NULL DEFAULT '',
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
