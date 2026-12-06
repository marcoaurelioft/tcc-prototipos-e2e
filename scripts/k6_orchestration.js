import { buildOptions, createSummary, runPaymentFlow } from './lib/payment-flow.js';

const baseURL = __ENV.BASE_URL || 'http://localhost:8081';
export const options = buildOptions();

export default function () {
  runPaymentFlow(baseURL, 'orchestration');
}

export function handleSummary(data) {
  return createSummary(data);
}
