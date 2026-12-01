CREATE TABLE IF NOT EXISTS live_audience_sessions (
    room_id BIGINT UNSIGNED PRIMARY KEY,
    target SMALLINT UNSIGNED NOT NULL,
    FOREIGN KEY (room_id) REFERENCES live_rooms(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS live_audience_pool (
    seat SMALLINT UNSIGNED PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL UNIQUE,
    room_id BIGINT UNSIGNED NULL,
    KEY idx_audience_room_seat (room_id,seat),
    FOREIGN KEY (user_id) REFERENCES users(id),
    FOREIGN KEY (room_id) REFERENCES live_audience_sessions(room_id) ON DELETE SET NULL
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS live_viewer_presence (
    room_id BIGINT UNSIGNED NOT NULL,
    user_id BIGINT UNSIGNED NOT NULL,
    seen_at DATETIME(3) NOT NULL,
    PRIMARY KEY (room_id,user_id),
    KEY idx_viewer_last_seen (room_id,seen_at),
    FOREIGN KEY (room_id) REFERENCES live_audience_sessions(room_id) ON DELETE CASCADE
) ENGINE=InnoDB;

INSERT INTO live_audience_sessions(room_id,target)
SELECT id,90 + FLOOR(RAND()*21) FROM live_rooms WHERE status=1
ON DUPLICATE KEY UPDATE target=live_audience_sessions.target;
