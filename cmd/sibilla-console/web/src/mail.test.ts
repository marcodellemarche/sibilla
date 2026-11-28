// The mail preview: the sample data in its fields, in a page of its own.

import assert from 'node:assert/strict'
import test from 'node:test'
import { fill, previewDocument, sampleData } from './mail.ts'

test('the fields a mail reads are filled with the sample data', () => {
	const data = sampleData('https://notes.example.com/')
	assert.equal(fill('<a href="{{ .ConfirmationURL }}">{{.Token}}</a>', data), '<a href="https://notes.example.com/auth/v1/verify?token=8f3c2a&type=magiclink">123456</a>')
	assert.equal(fill('{{- .Email -}}', data), 'person@example.com')
})

test('what is not a field of the sample data is left as written', () => {
	const data = sampleData('')
	assert.equal(fill('{{ if .Data }}x{{ end }} {{ .Unknown }}', data), '{{ if .Data }}x{{ end }} {{ .Unknown }}')
	assert.equal(data.SiteURL, 'https://app.example.com')
})

test('the preview document is the filled template in a page of its own', () => {
	const page = previewDocument('<p>{{ .Token }}</p>', sampleData(''))
	assert.match(page, /^<!doctype html>.*<body><p>123456<\/p><\/body><\/html>$/)
})
