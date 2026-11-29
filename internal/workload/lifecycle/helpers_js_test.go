// SPDX-License-Identifier: Apache-2.0

package lifecycle

// scriptSource is a JavaScript check whose default export runs body.
func scriptSource(_ string, body string) []byte {
	return []byte("export default async function check(req, probe) {\n" + body + "\n}\n")
}

const passBody = `return { status: "pass", reason: "ready" };`
