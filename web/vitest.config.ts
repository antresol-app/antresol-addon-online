import { existsSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { defineConfig } from 'vitest/config'

// The suites drive this web part through the core's own SDK, player and test
// helpers, so they run on a core checkout: ANTRESOL_CORE = the tag the
// manifest's minCore names, with `npm ci` done in its web/ (as `make web` also
// needs). `make test-web` passes it on.
//   ANTRESOL_CORE=<core checkout> npm test
const core = process.env.ANTRESOL_CORE ? resolve(process.env.ANTRESOL_CORE) : ''
const coreWeb = join(core, 'web')
if (!core || !existsSync(join(coreWeb, 'src/addons/sdk.ts')) || !existsSync(join(coreWeb, 'node_modules/react'))) {
  throw new Error(
    'web tests: set ANTRESOL_CORE=<a core checkout at the tag of the manifest\'s minCore, with `npm ci` done in its web/>',
  )
}

export default defineConfig({
  // the core's build edition: its screens carry no acquisition code
  define: { __LIBRARY_EDITION__: 'true' },
  resolve: {
    // the core's stub-aware extension list (web/vite.config.ts)
    extensions: ['.mjs', '.js', '.mts', '.ts', '.jsx', '.tsx', '.json', '.stub.ts', '.stub.tsx'],
    alias: [
      // the SDK as source, not the packed package: the app's own Player, Button, ...
      { find: /^@antresol\/addon-sdk$/, replacement: join(coreWeb, 'src/addons/sdk.ts') },
      { find: /^@antresol\/test-core\//, replacement: join(coreWeb, 'src/') },
      { find: /^@antresol\/test-registry$/, replacement: join(coreWeb, 'src/addons/registry.ts') },
      // one copy of React and of what renders with it: the core's sources and
      // setup file import theirs from the core's node_modules, so the tests
      // must not bring another
      {
        find: /^(react|react-dom|react-router|hls\.js|@testing-library\/[^/]+)(\/.*)?$/,
        replacement: join(coreWeb, 'node_modules/$1$2'),
      },
    ],
  },
  // the core's files and node_modules are read from outside this folder
  server: { fs: { strict: false } },
  test: {
    environment: 'jsdom',
    globals: false,
    setupFiles: [join(coreWeb, 'src/test/setup.ts')],
    testTimeout: 15_000, // above the wait for the player's chunk
    include: ['src/**/__tests__/**/*.test.{ts,tsx}'],
    css: { modules: { classNameStrategy: 'non-scoped' } },
  },
})
