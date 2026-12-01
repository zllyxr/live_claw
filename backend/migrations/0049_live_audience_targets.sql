-- Existing broadcasts keep their real viewer presence while their assigned audience is resized.
UPDATE live_audience_sessions s JOIN live_rooms r ON r.id=s.room_id
SET s.target=50+FLOOR(RAND()*151)
WHERE r.status=1;
