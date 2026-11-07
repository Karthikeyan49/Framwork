// Launch the browser the way @playwright/test of the repository would (headless shell, then the full chromium), load a data: page, close.
const { chromium } = require(process.argv[2]);
(async () => {
  for (const [label, opts] of [['headless-shell (default of playwright test)', {}], ['chromium channel (new headless)', { channel: 'chromium' }]]) {
    try {
      const b = await chromium.launch(opts);
      const p = await b.newPage();
      await p.setContent('<h1 id=x>ok</h1>');
      console.log('PASS', label, 'version', b.version(), 'text', await p.textContent('#x'));
      await b.close();
    } catch (e) { console.log('FAIL', label, String(e.message).split('\n')[0]); }
  }
})();
