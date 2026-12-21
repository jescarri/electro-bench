// Headless Chromium uses the board's pages through the jig's web proxy: it loads a page, submits a form, and exchanges
// WebSocket messages. Run by check.sh, which gives it:
//   JIG_PROXY  the proxy, such as http://192.168.2.97:8081
//   JIG_RUN    the run ID, the proxy's user name
//   JIG_TOKEN  the token, the proxy's password
//   BOARD      the board's web server, such as http://192.168.4.1
import { chromium } from 'playwright';

const { JIG_PROXY, JIG_RUN, JIG_TOKEN, BOARD } = process.env;
const browser = await chromium.launch({ proxy: { server: JIG_PROXY, username: JIG_RUN, password: JIG_TOKEN } });
const step = (name) => console.log(`browser: ${name}`);
try {
  const page = await browser.newPage();
  await page.goto(`${BOARD}/`, { timeout: 15000 });
  step(`page loaded, setting ${await page.textContent('#setting')}`);

  const value = `purple-${Date.now() % 10000}`;
  await page.fill('#value', value);
  await Promise.all([page.waitForURL(`${BOARD}/`), page.click('#save')]);
  const shown = await page.textContent('#setting');
  if (shown !== value) throw new Error(`the form did not save: the page shows ${shown}, not ${value}`);
  step(`form submitted, setting ${shown}`);

  await page.goto(`${BOARD}/ws`, { timeout: 15000 });
  await page.waitForSelector('#state:text("open")', { timeout: 10000 });
  for (const text of ['hello', 'jig']) {
    await page.fill('#text', text);
    await page.click('#send');
    await page.waitForSelector(`#log li:text-is("echo ${text}")`, { timeout: 5000 });
    step(`WebSocket: sent ${text}, got echo ${text}`);
  }
  console.log('browser: ok');
} finally {
  await browser.close();
}
