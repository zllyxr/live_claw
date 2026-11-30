ALTER TABLE live_rooms
    DROP CHECK live_rooms_chk_1,
    ADD CONSTRAINT live_rooms_chk_1 CHECK (provider IN ('douyin','xvlive'));

UPDATE system_settings
SET setting_value=JSON_ARRAY_APPEND(setting_value,'$.allowed','xvlive'), version=version+1
WHERE setting_key='live.provider'
  AND JSON_EXTRACT(setting_value,'$.allowed')=JSON_ARRAY('douyin');
