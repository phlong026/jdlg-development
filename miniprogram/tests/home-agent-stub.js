'use strict';

// Isolate the Agent in existing homepage share/estimate/nickname regressions.
// Its real controller, API and profile lifecycle run in agent-home*.test.js.
module.exports = {
  initialAgentHomeData: () => ({}),
  createAgentHomeController: () => ({ show() {}, hide() {}, destroy() {} }),
};
