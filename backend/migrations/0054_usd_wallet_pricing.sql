-- New catalog prices only. Paid and pending orders keep their agreed terms.
START TRANSACTION;
UPDATE recharge_products
SET fiat_currency='USD', currency_scale=2, amount_minor=coin_amount*100, bonus_coin=0
WHERE fiat_currency<>'USD' OR currency_scale<>2 OR amount_minor<>coin_amount*100 OR bonus_coin<>0;

-- This limit is in USD cents. The gateway secret and verification hash are untouched.
UPDATE payment_channels SET max_amount_minor=5000000
WHERE channel_key='usdt' AND provider='bepusdt' AND currency='USD' AND currency_scale=2;

UPDATE payment_channels SET currency='USD',currency_scale=2,max_amount_minor=5000000
WHERE channel_key='usdt' AND provider='bepusdt' AND status=0 AND config_ciphertext IS NULL;
COMMIT;
