/** Leaves the app for another page. It is a module of its own so that tests can replace it. */
export function leaveTo(url: string) {
  window.location.assign(url)
}
