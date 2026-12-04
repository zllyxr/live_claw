<?php
// Run once against the dedicated, empty Mibew database before bringing up HTTP.
define('MAINTENANCE_MODE', 'install');
require '/var/www/html/libs/init.php';

$password = rtrim(stream_get_contents(STDIN), "\r\n");
if (strlen($password) < 16) {
    throw new RuntimeException('Pass a new administrator password on stdin.');
}
$installer = new Mibew\Maintenance\Installer(load_system_configs());
if (!$installer->checkRequirements() || !$installer->checkConnection()) {
    throw new RuntimeException(implode("\n", $installer->getErrors()));
}
if ($installer->isInstalled()) {
    throw new RuntimeException('Database already initialized.');
}
if (!$installer->createTables() || !$installer->setPassword($password) || !$installer->importLocales()) {
    throw new RuntimeException(implode("\n", $installer->getErrors()));
}
echo "Mibew administrator and locales initialized.\n";
