-- The emails that apps have sent, without what is in them and who gets them.
CREATE TABLE emails (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    app        TEXT NOT NULL,
    at         INTEGER NOT NULL,
    recipients INTEGER NOT NULL,
    -- '' while the email is on its way, "sent" if the mail server has it, "failed" if not, "unknown"
    -- if nobody can say, or "limited" for the first one of a day that was more than the app may send.
    result     TEXT NOT NULL,
    problem    TEXT NOT NULL
) STRICT;

CREATE INDEX emails_by_app ON emails (app, id);
