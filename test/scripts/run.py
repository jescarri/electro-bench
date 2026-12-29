#!/usr/bin/env python3
"""Runs every test in this folder, four at a time: each has its own temporary folder and mostly waits for programs."""
import concurrent.futures
import pathlib
import sys
import unittest


def cases(suite):
    for t in suite:
        if isinstance(t, unittest.TestSuite):
            yield from cases(t)
        else:
            yield t


def run(test):
    result = unittest.TestResult()
    test.run(result)
    return test, result


tests = list(cases(unittest.defaultTestLoader.discover(str(pathlib.Path(__file__).parent), "*_test.py")))
bad = 0
with concurrent.futures.ThreadPoolExecutor(4) as pool:
    for test, result in pool.map(run, tests):
        for _, trace in result.failures + result.errors:
            bad += 1
            print(f"FAIL: {test.id()}\n{trace}", file=sys.stderr)
print(f"script tests: {len(tests)} run, {bad} failures")
sys.exit(1 if bad or not tests else 0)
