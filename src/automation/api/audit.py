"""Audit access log endpoint — lets teams like IAM query who used Temporal.

Reads from the ``audit_access_log`` table that the Go authorizer writes to.
"""

from __future__ import annotations

import os
from datetime import datetime, timedelta, timezone
from typing import Annotated

from fastapi import APIRouter, Depends, Header, HTTPException, Query
from psycopg.rows import dict_row
from psycopg_pool import ConnectionPool

router = APIRouter(prefix="/api/audit", tags=["audit"])

_AUDIT_API_KEY = os.environ.get("AUDIT_API_KEY", "")
_MAX_RANGE_DAYS = 30
_DEFAULT_LIMIT = 100
_MAX_LIMIT = 1000

_ACTION_MAP: dict[str, str] = {
    "UserLogin": "Login",
    "StartWorkflowExecution": "Start Workflow",
    "SignalWorkflowExecution": "Signal Workflow",
    "SignalWithStartWorkflowExecution": "Signal+Start Workflow",
    "TerminateWorkflowExecution": "Terminate Workflow",
    "CancelWorkflowExecution": "Cancel Workflow",
    "RequestCancelWorkflowExecution": "Request Cancel Workflow",
    "ResetWorkflowExecution": "Reset Workflow",
    "UpdateWorkflowExecution": "Update Workflow",
    "DescribeWorkflowExecution": "View Workflow Detail",
    "GetWorkflowExecutionHistory": "View Workflow History",
    "GetWorkflowExecutionHistoryReverse": "View Workflow History",
    "CountWorkflowExecutions": "Count Workflows",
    "ListWorkflowExecutions": "List Workflows",
    "ListOpenWorkflowExecutions": "List Open Workflows",
    "ListClosedWorkflowExecutions": "List Closed Workflows",
    "ListArchivedWorkflowExecutions": "List Archived Workflows",
    "QueryWorkflow": "Query Workflow",
    "DescribeNamespace": "View Namespace",
    "ListNamespaces": "List Namespaces",
    "RegisterNamespace": "Create Namespace",
    "UpdateNamespace": "Update Namespace",
    "GetClusterInfo": "View Cluster Info",
    "GetSystemInfo": "View System Info",
    "GetSearchAttributes": "View Search Attributes",
    "CreateSchedule": "Create Schedule",
    "UpdateSchedule": "Update Schedule",
    "DeleteSchedule": "Delete Schedule",
    "DescribeSchedule": "View Schedule",
    "ListSchedules": "List Schedules",
    "PatchSchedule": "Patch Schedule",
    "PollWorkflowTaskQueue": "Worker: Poll Workflow Task",
    "PollActivityTaskQueue": "Worker: Poll Activity Task",
    "RespondWorkflowTaskCompleted": "Worker: Complete Workflow Task",
    "RespondActivityTaskCompleted": "Worker: Complete Activity",
    "RespondActivityTaskFailed": "Worker: Fail Activity",
    "RecordActivityTaskHeartbeat": "Worker: Activity Heartbeat",
    "DescribeTaskQueue": "View Task Queue",
    "ListTaskQueuePartitions": "List Task Queue Partitions",
}


def _action_label(api: str) -> str:
    method = api.rsplit("/", 1)[-1] if "/" in api else api
    return _ACTION_MAP.get(method, method)


def _dsn() -> str:
    from urllib.parse import quote_plus

    host = os.environ.get("POSTGRES_HOST", os.environ.get("POSTGRES_SEEDS", "localhost"))
    port = os.environ.get("POSTGRES_PORT", os.environ.get("DB_PORT", "5432"))
    user = os.environ.get("POSTGRES_USER", "postgres")
    password = os.environ.get("POSTGRES_PWD", "")
    dbname = os.environ.get("POSTGRES_DBNAME", os.environ.get("DBNAME", "temporal"))
    sslmode = os.environ.get("POSTGRES_SSL_MODE", "disable")
    userinfo = quote_plus(user)
    if password:
        userinfo += f":{quote_plus(password)}"
    return f"postgresql://{userinfo}@{host}:{port}/{quote_plus(dbname)}?sslmode={sslmode}"


_pool: ConnectionPool | None = None


def get_pool() -> ConnectionPool:
    global _pool
    if _pool is None:
        _pool = ConnectionPool(_dsn(), min_size=1, max_size=5, open=True)
    return _pool


def _require_api_key(x_api_key: Annotated[str, Header()] = "") -> None:
    if not _AUDIT_API_KEY:
        return
    if x_api_key != _AUDIT_API_KEY:
        raise HTTPException(status_code=401, detail="Invalid or missing API key")


@router.get("/access-log", dependencies=[Depends(_require_api_key)])
async def list_access_log(
    email: str | None = Query(default=None),
    namespace: str | None = Query(default=None),
    allowed: bool | None = Query(default=None),
    date_from: datetime | None = Query(default=None, alias="from"),
    date_to: datetime | None = Query(default=None, alias="to"),
    limit: int = Query(default=_DEFAULT_LIMIT, ge=1, le=_MAX_LIMIT),
):
    """Query the audit access log with optional filters."""
    now = datetime.now(timezone.utc)
    if date_from is None:
        date_from = now - timedelta(days=7)
    if date_to is None:
        date_to = now
    if (date_to - date_from).days > _MAX_RANGE_DAYS:
        raise HTTPException(
            status_code=400,
            detail=f"Date range must not exceed {_MAX_RANGE_DAYS} days",
        )

    conditions = ["ts >= %(date_from)s", "ts <= %(date_to)s"]
    params: dict = {"date_from": date_from, "date_to": date_to, "limit": limit}

    if email is not None:
        conditions.append("email = %(email)s")
        params["email"] = email
    if namespace is not None:
        conditions.append("namespace = %(namespace)s")
        params["namespace"] = namespace
    if allowed is not None:
        conditions.append("allowed = %(allowed)s")
        params["allowed"] = allowed

    where = " AND ".join(conditions)
    query = f"SELECT id, ts, email, name, oid, roles, api, namespace, workflow_id, run_id, workflow_type, allowed FROM audit_access_log WHERE {where} ORDER BY ts DESC LIMIT %(limit)s"  # noqa: S608

    pool = get_pool()
    with pool.connection() as conn:
        with conn.cursor(row_factory=dict_row) as cur:
            cur.execute(query, params)
            rows = cur.fetchall()

    for row in rows:
        if row["ts"]:
            row["ts"] = row["ts"].isoformat()
        row["action"] = _action_label(row.get("api", ""))

    return {"count": len(rows), "rows": rows}
