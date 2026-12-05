-- Legacy hashes remain until the user supplies a verified transaction password.
ALTER TABLE users
    ADD COLUMN withdraw_password varchar(16) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NULL;
