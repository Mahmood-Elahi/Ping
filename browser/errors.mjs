/** A bounded protocol error. Never forward browser messages, which can include cookies or URLs. */
export class CollectorError extends Error {
  constructor(code, retryable = false) {
    super(code)
    this.code = code
    this.retryable = retryable
  }
}
