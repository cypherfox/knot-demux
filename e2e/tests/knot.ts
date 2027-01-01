// Sets up users, keys and pages through Knot's own API. Cookies are passed on by
// hand, because Knot marks them as Secure and the harness uses plain http.
const knot = 'http://knot'

export class KnotUser {
  private cookie = ''
  private csrf = ''
  private constructor(readonly email: string) {}

  /** Creates the workspace and its owner. This works once per Knot instance. */
  static async owner(email: string): Promise<KnotUser> {
    const user = new KnotUser(email)
    await user.call('POST', '/auth/setup', { email, password, display_name: 'Owner', workspace_name: 'e2e' })
    return user.logIn()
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

  private async call(method: string, path: string, body: unknown): Promise<Response> {
    const response = await fetch(knot + path, {
      method,
      headers: { 'Content-Type': 'application/json', Cookie: this.cookie, 'X-CSRF-Token': this.csrf },
      body: JSON.stringify(body),
    })
    if (!response.ok) throw new Error(`Knot answered ${method} ${path} with ${response.status}: ${await response.text()}`)
    return response
  }
}

const password = 'Correct-horse-battery-1'
