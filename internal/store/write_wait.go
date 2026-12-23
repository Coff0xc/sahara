package store

// WriteWait reports accumulated nanoseconds spent in the writer mutex and in
// acquiring a database connection and starting the SQLite write transaction.
type WriteWait struct {
	Starts, MutexNanos, BeginNanos uint64
}

func (value *Store) WriteWait() WriteWait {
	return WriteWait{
		Starts: value.writeStarts.Load(), MutexNanos: value.lockWaitNanos.Load(),
		BeginNanos: value.beginWaitNanos.Load(),
	}
}
