import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

const attempts = new Counter('business_attempts');
const terminal = new Counter('business_terminal');
const succeeded = new Counter('business_succeeded');
const successRate = new Rate('business_success');
const failedRate = new Rate('business_failed');
const timeoutRate = new Rate('business_timeout');
const serverE2E = new Trend('business_e2e_duration', true);
const observedE2E = new Trend('client_observed_e2e_duration', true);

const payStatuses = http.expectedStatuses(202);
const statusStatuses = http.expectedStatuses(200);

export function buildOptions() {
  const scenarioName = (__ENV.SCENARIO || '100').toLowerCase();
  const enforceThresholds = (__ENV.ENFORCE_THRESHOLDS || 'false').toLowerCase() === 'true';
  const thresholds = enforceThresholds && scenarioName !== 'saturation'
    ? {
        business_success: ['rate>0.95'],
        business_failed: ['rate<0.05'],
        business_timeout: ['rate<0.05'],
      }
    : {};

  return {
    scenarios: scenarioName === 'saturation'
      ? saturationScenario()
      : fixedRateScenario(Number(scenarioName)),
    thresholds,
    summaryTrendStats: ['avg', 'min', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
    noConnectionReuse: false,
    userAgent: 'tcc-payment-experiment/2.0',
    // Dynamic transaction IDs must never become metric tags. Retaining only
    // bounded system tags prevents one time series per /payments/{id} URL.
    systemTags: [
      'status',
      'method',
      'name',
      'scenario',
      'group',
      'check',
      'error',
      'error_code',
      'expected_response',
    ],
  };
}

export function runPaymentFlow(baseURL, architecture) {
  const observationStarted = Date.now();
  attempts.add(1, { architecture });

  const payResponse = http.post(
    `${baseURL}/payments`,
    JSON.stringify({ source: 'k6' }),
    {
      headers: { 'Content-Type': 'application/json' },
      responseCallback: payStatuses,
      tags: {
        name: 'POST /payments',
        architecture,
        operation: 'start_payment',
      },
    },
  );

  const accepted = check(payResponse, {
    'payment accepted': (response) => response.status === 202,
  });
  const id = accepted ? readString(payResponse, 'id') : null;
  if (!accepted || !id) {
    recordOutcome(architecture, false, true, false);
    return;
  }

  const timeoutMS = Number(__ENV.STATUS_TIMEOUT_MS || 10000);
  const pollIntervalMS = Number(__ENV.POLL_INTERVAL_MS || 50);
  const deadline = Date.now() + timeoutMS;
  let finalStatus = null;
  let durationMS = null;

  while (Date.now() < deadline) {
    const statusResponse = http.get(
      `${baseURL}/payments/${encodeURIComponent(id)}`,
      {
        responseCallback: statusStatuses,
        tags: {
          name: 'GET /payments/:id',
          architecture,
          operation: 'query_status',
        },
      },
    );

    if (statusResponse.status === 200) {
      const body = readJSON(statusResponse);
      if (body && (body.status === 'DONE' || body.status === 'FAILED')) {
        finalStatus = body.status;
        durationMS = Number(body.duration_ms);
        break;
      }
    }
    sleep(pollIntervalMS / 1000);
  }

  const success = finalStatus === 'DONE';
  const failed = finalStatus === 'FAILED';
  const timedOut = finalStatus === null;

  if ((success || failed) && Number.isFinite(durationMS) && durationMS >= 0) {
    serverE2E.add(durationMS, { architecture, outcome: finalStatus });
    observedE2E.add(Date.now() - observationStarted, { architecture, outcome: finalStatus });
  }
  recordOutcome(architecture, success, failed, timedOut);

  check({ success, failed, timedOut }, {
    'transaction reached terminal state': (result) => !result.timedOut,
    'transaction completed successfully': (result) => result.success,
  });
}

export function createSummary(data) {
  const selectedNames = [
    'business_attempts',
    'business_terminal',
    'business_succeeded',
    'business_success',
    'business_failed',
    'business_timeout',
    'business_e2e_duration',
    'client_observed_e2e_duration',
    'dropped_iterations',
    'http_req_failed',
    'http_reqs',
    'iterations',
  ];
  const selected = {};
  for (const name of selectedNames) {
    if (data.metrics[name]) selected[name] = data.metrics[name];
  }

  const concise = JSON.stringify({
    scenario: __ENV.SCENARIO || '100',
    metrics: selected,
  }, null, 2);
  const outputs = { stdout: `${concise}\n` };
  if (__ENV.SUMMARY_FILE) {
    outputs[__ENV.SUMMARY_FILE] = JSON.stringify(data, null, 2);
  }
  return outputs;
}

function fixedRateScenario(rate) {
  if (!Number.isFinite(rate) || rate <= 0) {
    throw new Error(`SCENARIO must be 100, 500, 1000, saturation, or another positive rate; received ${__ENV.SCENARIO}`);
  }
  const preAllocatedVUs = Number(__ENV.PRE_ALLOCATED_VUS || Math.max(100, Math.ceil(rate * 0.5)));
  const maxVUs = Number(__ENV.MAX_VUS || Math.max(500, rate * 2));

  return {
    payments: {
      executor: 'constant-arrival-rate',
      rate,
      timeUnit: '1s',
      duration: __ENV.DURATION || '2m',
      preAllocatedVUs,
      maxVUs,
      gracefulStop: __ENV.GRACEFUL_STOP || '15s',
    },
  };
}

function saturationScenario() {
  const rates = (__ENV.SATURATION_RATES || '100,500,1000,1500,2000')
    .split(',')
    .map((value) => Number(value.trim()))
    .filter((value) => Number.isFinite(value) && value > 0);
  if (rates.length === 0) throw new Error('SATURATION_RATES must contain positive numbers');

  const stages = [];
  for (const rate of rates) {
    stages.push({ target: rate, duration: __ENV.SATURATION_RAMP_DURATION || '15s' });
    stages.push({ target: rate, duration: __ENV.SATURATION_STAGE_DURATION || '45s' });
  }
  const maximumRate = Math.max(...rates);

  return {
    payments: {
      executor: 'ramping-arrival-rate',
      startRate: rates[0],
      timeUnit: '1s',
      stages,
      preAllocatedVUs: Number(__ENV.PRE_ALLOCATED_VUS || Math.max(500, Math.ceil(maximumRate * 0.5))),
      maxVUs: Number(__ENV.MAX_VUS || Math.max(2000, maximumRate * 2)),
      gracefulStop: __ENV.GRACEFUL_STOP || '15s',
    },
  };
}

function recordOutcome(architecture, success, failed, timedOut) {
  terminal.add(success || failed ? 1 : 0, { architecture });
  succeeded.add(success ? 1 : 0, { architecture });
  successRate.add(success, { architecture });
  failedRate.add(failed, { architecture });
  timeoutRate.add(timedOut, { architecture });
}

function readJSON(response) {
  try {
    return response.json();
  } catch (_) {
    return null;
  }
}

function readString(response, field) {
  const body = readJSON(response);
  return body && typeof body[field] === 'string' && body[field].length > 0
    ? body[field]
    : null;
}
