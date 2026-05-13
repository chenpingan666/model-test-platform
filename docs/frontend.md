# Frontend Skeleton

The management console lives in `client/` and implements the initial OpenSpec change `design-model-test-platform` frontend scope.

## Stack

- Vite + React + TypeScript
- Ant Design with compact Navigator-style console tokens
- React Router for top-level modules
- Jotai for small global preferences and request metadata
- axios client with `X-Request-ID`, redacted transport payloads, and error feedback
- Vitest + Testing Library for focused UI/API tests

## Pages

- `Overview`: provider health, key issues, model/run/cost metrics, failure trend drawer, latest runs
- `Providers`: provider table, add-provider form, key table, key health drawer, health/check actions
- `Models`: catalog table, capability matrix, discovery history, probe action, evidence drawer
- `Suites`: suite table, case editor, fixture summary, budget fields, expansion preview drawer
- `Runs`: active progress, run history, pause/resume/cancel actions, job table, detail drawer
- `Results`: filters, result table, attempt timeline, usage/cost/stream metrics, redacted evidence, artifacts
- `Reports`: run comparison, export creation, export history, download actions
- `Settings`: console preferences, API/runtime/security placeholders

## Commands

```bash
cd client
npm install
npm run dev
npm run build
npm run test
npm run lint
```

The mock layer is enabled by default so the console can run before backend APIs exist. Set `VITE_USE_MOCKS=false` when replacing the facade with real endpoints.

## API Integration Notes

The frontend currently calls `platformApi`, which delegates to `mockApi`. Keep page components on the facade and replace mock calls with REST calls through `request<T>()` in `src/api/client.ts` as backend endpoints land.

All request payloads and result evidence should pass through `redactEvidence` before transport or rendering. The UI intentionally displays only key previews and redaction markers, never plaintext secrets.
