FROM python:3.13-slim

ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 PYTHONPATH=/app
WORKDIR /app

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY src/ .

USER 10001:10001
EXPOSE 8080

# One process only: provider, state and request data live in its memory.
# uvicorn's access log is off because it would print OAuth codes; see main.py.
CMD ["uvicorn", "aggregator.main:create_app", "--factory", "--host", "0.0.0.0", "--port", "8080", "--no-access-log"]
