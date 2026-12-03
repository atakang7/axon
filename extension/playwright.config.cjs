const { defineConfig }=require('@playwright/test');
module.exports=defineConfig({testDir:'./test',testMatch:'**/*.spec.cjs',fullyParallel:true,workers:2,timeout:30000,use:{headless:true,viewport:{width:474,height:940},channel:process.env.CORTEX_TEST_CHANNEL || (process.platform==='win32'?'chrome':undefined),screenshot:'only-on-failure',trace:'retain-on-failure'},reporter:'list'});
