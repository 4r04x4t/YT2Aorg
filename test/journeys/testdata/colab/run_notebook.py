"""Runs steps of a notebook in a real Jupyter kernel, as a person does in Google Colab.

usage: run_notebook.py NOTEBOOK STEPS EXECUTED

STEPS is a JSON list. Each step names a cell and may fill in its form, answer hidden questions, or
press the stop button when a text appears. "code" runs code that is not in the notebook:

    {"cell": "archive", "form": {"links": "https://..."}, "answers": ["..."], "stop_at": "Uploading"}
    {"cell": "variables", "code": "print(globals())"}

Like Colab, this changes the source of the cell when a form is filled in. Everything that people see
goes to the standard output. EXECUTED gets the notebook with all outputs after every change.
"""

import copy
import json
import re
import sys
import time

from jupyter_client.manager import start_new_kernel

notebook_path, steps_path, executed_path = sys.argv[1:]


def fill_in(cell, form):
    source = ''.join(cell['source'])
    for field, value in form.items():
        source, count = re.subn(rf'(?m)^{field} = .*?(?=  # @param)', lambda _: f'{field} = {value!r}', source)
        assert count == 1, f'the form of {cell["id"]} has no field {field}'
    cell['source'] = source.splitlines(keepends=True)


class Screen:
    """What is below one cell."""

    def __init__(self, cell, save):
        self.cell, self.save, self.by_display_id = cell, save, {}

    def text(self):
        parts = []
        for output in self.cell['outputs']:
            if output['output_type'] == 'stream':
                parts.append(output['text'])
            elif output['output_type'] == 'error':
                parts.append('\n'.join(output['traceback']) + '\n')
            else:
                parts.append(output['data'].get('text/plain', '') + '\n')
        return ''.join(parts)

    def show(self, message):
        kind, content = message['header']['msg_type'], message['content']
        outputs = self.cell['outputs']
        if kind == 'stream':
            if outputs and outputs[-1].get('name') == content['name']:
                outputs[-1]['text'] += content['text']
            else:
                outputs.append({'output_type': kind, 'name': content['name'], 'text': content['text']})
        elif kind in ('display_data', 'execute_result'):
            outputs.append({'output_type': 'display_data', 'data': content['data'], 'metadata': content['metadata']})
            self.by_display_id[content.get('transient', {}).get('display_id')] = outputs[-1]
        elif kind == 'update_display_data':
            self.by_display_id[content['transient']['display_id']]['data'] = content['data']
        elif kind == 'error':
            outputs.append({'output_type': kind, **{key: content[key] for key in ('ename', 'evalue', 'traceback')}})
        else:
            return
        self.save()


def main():
    with open(notebook_path, encoding='utf-8') as file:
        notebook = json.load(file)
    with open(steps_path, encoding='utf-8') as file:
        steps = json.load(file)
    cells = {cell['id']: cell for cell in notebook['cells']}
    executed = {**notebook, 'cells': []}

    def save():
        with open(executed_path, 'w', encoding='utf-8') as file:
            json.dump(executed, file)

    manager, client = start_new_kernel()
    try:
        for step in steps:
            if 'code' in step:
                cells[step['cell']] = {'cell_type': 'code', 'source': [step['code']], 'outputs': []}
            cell = copy.deepcopy(cells[step['cell']])
            fill_in(cell, step.get('form', {}))
            executed['cells'].append(cell)
            screen, answers = Screen(cell, save), list(step.get('answers', []))
            stop_at = [step['stop_at']] if 'stop_at' in step else []

            def on_output(message):
                screen.show(message)
                if stop_at and stop_at[0] in screen.text():
                    stop_at.clear()
                    manager.interrupt_kernel()

            def on_question(message):
                hidden = message['content']['password']
                screen.show({'header': {'msg_type': 'stream'}, 'content': {
                    'name': 'stdout', 'text': f'{message["content"]["prompt"]}{"[hidden]" if hidden else "[VISIBLE]"}\n'}})
                client.input(answers.pop(0) if answers else '')

            print(f'===== {step["cell"]} {step.get("form", "")}', flush=True)
            while True:
                reply = client.execute_interactive(''.join(cell['source']), allow_stdin=True,
                                                   output_hook=on_output, stdin_hook=on_question)
                if reply['content']['status'] != 'aborted':
                    break
                # Right after an error the kernel drops what is sent to it. No person is that fast.
                time.sleep(0.2)
            print(screen.text() + f'===== {step["cell"]}: {reply["content"]["status"]}', flush=True)
    finally:
        manager.shutdown_kernel(now=True)


main()
