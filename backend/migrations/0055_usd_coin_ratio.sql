-- Preserve catalog USD prices. Existing orders keep their original coin snapshots.
START TRANSACTION;
UPDATE recharge_products
SET name = IF(REPLACE(name, ' ', '') = CONCAT(coin_amount, '星币'),
              CONCAT(amount_minor DIV 10, ' 星币'), name),
    coin_amount = amount_minor DIV 10
WHERE fiat_currency='USD' AND currency_scale=2 AND MOD(amount_minor,10)=0
  AND amount_minor>0 AND coin_amount<>amount_minor DIV 10;

-- Unconfigured, disabled local channel definitions have no existing settlement
-- contract. Align their catalog currency without activating a payment method.
UPDATE payment_channels SET currency='USD'
WHERE status=0 AND currency='CNY' AND currency_scale=2 AND config_ciphertext IS NULL
  AND provider IN ('manual_bank','alipay','wechatpay') AND min_amount_minor IN (0,1) AND max_amount_minor=0;
COMMIT;
