import { FakeServer } from './server.js';

/** Lets "npm run dev" answer the API by itself. FAKE names the scenario. */
export function fakeApi() {
  return {
    name: 'yt2aorg-fake-api',
    /** @type {'serve'} */
    apply: 'serve',
    configureServer(vite) {
      if (process.env.VITEST) return;
      const fake = new FakeServer({ scenario: process.env.FAKE });
      vite.httpServer?.once('close', () => fake.stop());
      vite.middlewares.use(async (request, response, next) => {
        try {
          if (!(await fake.handleApi(request, response))) next();
        } catch (error) {
          next(error);
        }
      });
    }
  };
}
