// SPDX-License-Identifier: Apache-2.0

// Package quota enforces BackendQuota call limits in the forwarder: Cache
// indexes the backend_quotas projection by target and by model, IsCall says
// whether a request is a counted call, and Counter counts it in Valkey.
package quota
