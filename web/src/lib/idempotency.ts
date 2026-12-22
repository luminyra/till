// Once keeps the idempotency key of a form that moves money. The key stays
// while what became of the last attempt is unknown, because the network or
// the server failed on the way: sending the form again, even after closing
// and opening it, then repeats that attempt rather than making another. Once
// till has answered, for or against, the next attempt gets a key of its own.
export class Once {
  private key: string;
  private readonly fresh: () => string;

  constructor(fresh: () => string) {
    this.fresh = fresh;
    this.key = fresh();
  }

  async run<T>(send: (key: string) => Promise<T>): Promise<T> {
    try {
      const result = await send(this.key);
      this.key = this.fresh();
      return result;
    } catch (e) {
      if (answered(e)) this.key = this.fresh();
      throw e;
    }
  }
}

// answered says whether an error is till's refusal, which changed nothing,
// rather than a failure on the way or inside, which may have.
export function answered(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status;
  return typeof status === "number" && status >= 400 && status < 500 && status !== 401 && status !== 408;
}
