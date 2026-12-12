// LoginRequired replaces the app when this browser holds no valid token.
// The token reaches a browser only through a one-time login URL; see
// docs/security/auth.md.
export function LoginRequired() {
  return (
    <main className="login-required" aria-labelledby="login-required-title">
      <h1 id="login-required-title">Sign in to panemux</h1>
      <p>This browser is not signed in. On the machine running panemux, run:</p>
      <pre><code>panemux login-url</code></pre>
      <p>
        Open the URL it prints within a minute. Pass it the same <code>--config</code> and{' '}
        <code>--port</code> as the server. Through a forwarded port or a proxy, append the printed
        path and fragment to the address you use.
      </p>
    </main>
  )
}
