import React from 'react'
import ReactDOM from 'react-dom/client'
import '@xterm/xterm/css/xterm.css'
import { App } from './App'
import { LoginRequired } from './components/LoginRequired'
import { apiFetch, consumeLoginFragment } from './utils/auth'
import './styles/terminal.css'
import './styles/fonts.css'
import './styles/attention.css'
import './styles/taskDashboard.css'
import './styles/preview.css'

// A login fragment is traded for the token before anything else asks the
// server; a browser the server refuses sees how to sign in instead.
async function start() {
  await consumeLoginFragment()
  const res = await apiFetch('/api/session').catch(() => null)
  const signedOut = res?.status === 401
  if (signedOut) {
    // A login URL pasted into this tab changes only the fragment, which
    // does not reload the page.
    window.addEventListener('hashchange', () => {
      if (window.location.hash.startsWith('#login=')) window.location.reload()
    })
  }
  ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
      {signedOut ? <LoginRequired /> : <App />}
    </React.StrictMode>
  )
}

void start()
