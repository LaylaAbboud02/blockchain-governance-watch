// Package e2e holds the end-to-end integration tests of the crawl pipeline
// (build tag "integration"): submission, dispatcher, Asynq workers, the HTTP
// fetcher, the BIPs adapter and PostgreSQL, against local httptest servers
// that serve the saved BIP fixtures, with on-demand failures (internal/failsim)
// for the failure scenarios. No external website is contacted.
//
// They need a disposable PostgreSQL (TEST_DATABASE_URL, database name ending
// in "_test") and a disposable loopback Redis (TEST_REDIS_ADDR); see
// internal/testenv and the README.
package e2e
