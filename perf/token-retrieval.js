// Load test of the token path: GET /{provider}/{user}, then poll until the token arrives.
// Runs in the cluster as a Job; see scripts/perf.sh.
import http from 'k6/http';
import { check, fail, sleep } from 'k6';
import { Counter, Trend } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL;
const OIDC_URL = __ENV.OIDC_URL;
const DURATION = Number(__ENV.DURATION_SECONDS || 20);
const LEVELS = [1, 10, 50];
const POLL_SECONDS = 0.01;

const tokenLatency = new Trend('token_latency', true); // 202 request sent -> token in hand
const acceptLatency = new Trend('accept_latency', true); // the 202 alone
const tokens = new Counter('tokens');
const failures = new Counter('failures');

// One scenario per level, one after another with a short gap.
const scenarios = {};
const thresholds = { failures: ['count==0'] };
LEVELS.forEach((vus, i) => {
  const name = `vus_${vus}`;
  scenarios[name] = {
    executor: 'constant-vus',
    vus,
    duration: `${DURATION}s`,
    startTime: `${i * (DURATION + 5)}s`,
    gracefulStop: '5s',
  };
  // k6 only reports per-scenario numbers for metrics that have a threshold.
  thresholds[`token_latency{scenario:${name}}`] = ['p(95)<5000'];
  thresholds[`accept_latency{scenario:${name}}`] = ['p(95)<5000'];
  thresholds[`tokens{scenario:${name}}`] = ['count>0'];
});

export const options = {
  scenarios,
  thresholds,
  summaryTrendStats: ['med', 'p(95)', 'max'],
};

export function setup() {
  const body = {
    name: 'perf',
    type: 'oidc',
    client_id: 'perf-client',
    client_secret: 'not-a-real-secret',
    issuer_url: `${OIDC_URL}/default`,
  };
  const json = { headers: { 'Content-Type': 'application/json' } };
  if (http.post(`${BASE_URL}/providers`, JSON.stringify(body), json).status >= 300) {
    fail('could not register the provider');
  }
  const started = http.post(`${BASE_URL}/providers/perf/users/load/connect`).json();
  const consent = http.get(started.auth_url, { redirects: 0 });
  const query = consent.headers.Location.split('?')[1];
  if (http.get(`${BASE_URL}/callback?${query}`).status !== 200) {
    fail('could not connect the user');
  }
}

export default function () {
  const start = Date.now();
  const accepted = http.get(`${BASE_URL}/perf/load`, { tags: { name: 'accept' } });
  if (!check(accepted, { 'is 202': (r) => r.status === 202 })) {
    failures.add(1);
    sleep(0.1);
    return;
  }
  acceptLatency.add(accepted.timings.duration);

  for (;;) {
    const poll = http.get(`${BASE_URL}${accepted.headers.Location}`, { tags: { name: 'poll' } });
    const status = poll.status === 200 ? poll.json('status') : 'failed';
    if (status === 'done') {
      tokenLatency.add(Date.now() - start);
      tokens.add(1);
      return;
    }
    if (status === 'failed') {
      failures.add(1);
      return;
    }
    sleep(POLL_SECONDS);
  }
}

export function handleSummary(data) {
  const ms = (value) => `${value.toFixed(1)} ms`;
  const rows = LEVELS.map((vus) => {
    const values = (metric) => data.metrics[`${metric}{scenario:vus_${vus}}`].values;
    const token = values('token_latency');
    const accept = values('accept_latency');
    const rate = (values('tokens').count / DURATION).toFixed(0);
    return `| ${vus} | ${rate}/s | ${ms(token.med)} | ${ms(token['p(95)'])} | ${ms(token.max)} | ${ms(accept.med)} | ${ms(accept['p(95)'])} |`;
  });
  const failed = data.metrics.failures ? data.metrics.failures.values.count : 0;
  return {
    stdout: [
      '| Concurrent callers | Tokens | Token p50 | Token p95 | Token max | 202 p50 | 202 p95 |',
      '|---|---|---|---|---|---|---|',
      ...rows,
      '',
      `Failed requests: ${failed}. Each level ran for ${DURATION} s.`,
      '',
    ].join('\n'),
  };
}
