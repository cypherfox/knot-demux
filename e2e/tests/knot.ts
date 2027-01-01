// Sets up users, keys and pages through Knot's own API. Cookies are passed on by
// hand, because Knot marks them as Secure and the harness uses plain http.
const knot = 'http://knot'

export class KnotUser {
  private cookie = ''
  private csrf = ''
  private constructor(readonly email: string) {}

  /** The owner of the workspace. Whichever test comes first creates both. */
  static async owner(): Promise<KnotUser> {
    const user = new KnotUser('owner@example.com')
    const setup = { email: user.email, password, display_name: 'Owner', workspace_name: 'e2e' }
    for (let attempt = 1; ; attempt++) {
      // Fails if another test has done it, or is doing it right now.
      await user.call('POST', '/auth/setup', setup).catch(() => {})
      try {
        return await user.logIn()
      } catch (error) {
        if (attempt === 10) throw error
        await new Promise((done) => setTimeout(done, 500))
      }
    }
  }

  async addMember(email: string): Promise<KnotUser> {
    await this.call('POST', '/api/workspace/members', { email, role: 'editor', password, display_name: 'Member' })
    return new KnotUser(email).logIn()
  }

  private async logIn(): Promise<KnotUser> {
    const response = await this.call('POST', '/auth/login', { email: this.email, password })
    const cookies = response.headers.getSetCookie().map((c) => c.split(';')[0]!)
    this.cookie = cookies.join('; ')
    this.csrf = cookies.find((c) => c.startsWith('csrf='))!.slice('csrf='.length)
    return this
  }

  async createKey(...scopes: string[]): Promise<string> {
    const response = await this.call('POST', '/api/auth/api-keys', { name: 'demux', scopes, expires_in_days: 30 })
    return (await response.json()).key
  }

  async createPage(title: string, parent_id: string | null = null): Promise<string> {
    return (await (await this.call('POST', '/api/docs', { title, parent_id })).json()).id
  }

  /** Hides a page and those below it from everybody else. */
  async restrict(page: string) {
    await this.call('PUT', `/api/docs/${page}/restricted`, { restricted: true })
  }

  async move(page: string, parent_id: string | null) {
    await this.call('POST', `/api/docs/${page}/move`, { parent_id })
  }

  /** Archives a page and those below it. */
  async archive(page: string) {
    await this.call('DELETE', `/api/docs/${page}`, {})
  }

  async restore(page: string) {
    await this.call('POST', `/api/docs/${page}/restore`, {})
  }

  /** Deletes an archived page for good, with those below it. */
  async purge(page: string) {
    await this.call('POST', `/api/docs/${page}/purge`, {})
  }

  /** Adds a paragraph to a page. */
  async write(page: string, text: string) {
    await this.call('POST', `/api/docs/${page}/markdown`, text, 'text/markdown')
  }

  private async call(method: string, path: string, body: unknown, type = 'application/json'): Promise<Response> {
    const response = await fetch(knot + path, {
      method,
      headers: { 'Content-Type': type, Cookie: this.cookie, 'X-CSRF-Token': this.csrf },
      body: type === 'application/json' ? JSON.stringify(body) : String(body),
    })
    if (!response.ok) throw new Error(`Knot answered ${method} ${path} with ${response.status}: ${await response.text()}`)
    return response
  }
}

const password = 'Correct-horse-battery-1'
