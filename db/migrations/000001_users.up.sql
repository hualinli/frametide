CREATE TABLE users (
    id bigint PRIMARY KEY CHECK (id > 0),
    username varchar(32) NOT NULL CHECK (char_length(username) > 0),
    password_hash text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The same unique index arbitrates both concurrent sign-ups and renames.
CREATE UNIQUE INDEX users_username_key ON users (lower(username));
