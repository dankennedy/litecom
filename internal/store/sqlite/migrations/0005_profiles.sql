-- Blob key prefix of the user's uploaded avatar; '' means the generated identicon.
ALTER TABLE users ADD COLUMN avatar_key TEXT NOT NULL DEFAULT '';
