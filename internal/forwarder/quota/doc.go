// SPDX-License-Identifier: Apache-2.0

// Package quota enforces BackendQuota call limits in the forwarder: Cache
// indexes the backend_quotas projection by target and by model, Calls says
// how many counted calls a request holds, and Counter counts it in Valkey.
package quota
