// @ts-nocheck
'use strict';
const REQUEST_PATH = '/api/v1/miniprogram/customer-service/consultation-requests/with-contact-method';
const UNIFIED_REQUEST_PATH = '/api/v1/miniprogram/customer-service/requests';
function optionalConsultationHeaders(path, headers, readerEntryToken) {
  if (path !== REQUEST_PATH && path !== UNIFIED_REQUEST_PATH) return headers;
  try {
    const tracking = require('./index');
    const sdk = tracking.consented() && tracking.getSDK();
    if (!sdk || !sdk.diagnostics().enabled) return headers;
    // No demand text, contact details or private-page events are added. The
    // server separately verifies the signed account and committed lead ID.
    const token = readerEntryToken === undefined ? sdk.context()?.entry_token :
      sdk.validReaderConsultationToken?.(readerEntryToken) && readerEntryToken;
    if (token) return { ...headers, 'X-Tracking-Token': token };
  } catch (_) { /* Analytics failure must not block a consultation request. */ }
  return headers;
}
module.exports = { REQUEST_PATH, UNIFIED_REQUEST_PATH, optionalConsultationHeaders };
export {};
