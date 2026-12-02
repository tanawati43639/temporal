"""Send email via Azure Email Communication Service."""

from __future__ import annotations

import logging
from dataclasses import dataclass, field

from azure.communication.email import EmailClient

logger = logging.getLogger(__name__)


@dataclass
class EmailRecipient:
    address: str
    display_name: str = ""


@dataclass
class EmailMessage:
    subject: str
    to: list[EmailRecipient]
    html_body: str = ""
    plain_text_body: str = ""
    cc: list[EmailRecipient] = field(default_factory=list)
    bcc: list[EmailRecipient] = field(default_factory=list)


def _build_recipients(
    recipients: list[EmailRecipient],
) -> list[dict[str, str]]:
    return [
        {"address": r.address, "displayName": r.display_name}
        for r in recipients
    ]


def send_email(
    connection_string: str,
    sender_address: str,
    message: EmailMessage,
    *,
    timeout_seconds: int = 120,
) -> str:
    """Send an email and poll until the operation completes.

    Returns the message ID on success; raises on failure.
    """
    client = EmailClient.from_connection_string(connection_string)

    email_content: dict = {"subject": message.subject}
    if message.html_body:
        email_content["html"] = message.html_body
    if message.plain_text_body:
        email_content["plainText"] = message.plain_text_body

    recipients: dict = {"to": _build_recipients(message.to)}
    if message.cc:
        recipients["cc"] = _build_recipients(message.cc)
    if message.bcc:
        recipients["bcc"] = _build_recipients(message.bcc)

    poller = client.begin_send(
        {
            "senderAddress": sender_address,
            "content": email_content,
            "recipients": recipients,
        }
    )

    result = poller.result(timeout=timeout_seconds)
    status = result.get("status")
    message_id = result.get("id", "")

    if status == "Succeeded":
        logger.info("Email sent — message_id=%s", message_id)
        return message_id

    error = result.get("error", {})
    raise RuntimeError(
        f"Email send failed: status={status}, "
        f"code={error.get('code')}, message={error.get('message')}"
    )


# ---------------------------------------------------------------------------
# Quick CLI test
# ---------------------------------------------------------------------------
if __name__ == "__main__":
    import os

    conn_str = os.environ["AZURE_EMAIL_CONNECTION_STRING"]
    sender = os.environ["AZURE_EMAIL_SENDER_ADDRESS"]

    msg = EmailMessage(
        subject="Test from Azure Email Communication Service",
        to=[EmailRecipient(address="recipient@example.com")],
        plain_text_body="Hello from Python!",
        html_body="<h1>Hello</h1><p>Sent via Azure Email Communication Service.</p>",
    )

    mid = send_email(conn_str, sender, msg)
    print(f"Sent — message ID: {mid}")
